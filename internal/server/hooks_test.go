package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/markdown"
)

func TestHookFormats(t *testing.T) {
	gh, gl, se := "X-GitHub-Event", "X-Gitlab-Event", "Sentry-Hook-Resource"
	for _, c := range []struct {
		name, kind, header, event, file, body, want string
		fails                                       bool
	}{
		// one row per fixture in testdata/hooks
		{name: "github push", kind: "github", header: gh, event: "push", file: "github_push.json",
			want: "**Codertocat** pushed 1 commit to [Codertocat/Hello-World](https://github.com/Codertocat/Hello-World) `master`\n- [`6113728`](https://github.com/Codertocat/Hello-World/commit/6113728f27ae82c7b1a177c8d03f9e96e0adf246) Initial commit"},
		{name: "github pr opened", kind: "github", header: gh, event: "pull_request", file: "github_pull_request_opened.json",
			want: "**Codertocat** opened pull request [#2 Update the README with new information.](https://github.com/Codertocat/Hello-World/pull/2) in Codertocat/Hello-World"},
		{name: "github pr merged", kind: "github", header: gh, event: "pull_request", file: "github_pull_request_merged.json",
			want: "**Codertocat** merged pull request [#2 Update the README with new information.](https://github.com/Codertocat/Hello-World/pull/2) in Codertocat/Hello-World"},
		{name: "github issue opened", kind: "github", header: gh, event: "issues", file: "github_issues_opened.json",
			want: "**Codertocat** opened issue [#1 Spelling error in the README file](https://github.com/Codertocat/Hello-World/issues/1) in Codertocat/Hello-World"},
		{name: "github comment", kind: "github", header: gh, event: "issue_comment", file: "github_issue_comment_created.json",
			want: "**Codertocat** commented on [#1 Spelling error in the README file](https://github.com/Codertocat/Hello-World/issues/1#issuecomment-492700400) in Codertocat/Hello-World\n> You are totally right! I'll get this fixed right away."},
		{name: "github release", kind: "github", header: gh, event: "release", file: "github_release_published.json",
			want: "**Codertocat** published release [0.0.1](https://github.com/Codertocat/Hello-World/releases/tag/0.0.1) in Codertocat/Hello-World"},
		{name: "github workflow", kind: "github", header: gh, event: "workflow_run", file: "github_workflow_run_completed.json",
			want: "✅ Workflow **test** success on `master` in octo-org/octo-repo ([run](https://github.com/octo-org/octo-repo/actions/runs/289782451))"},
		{name: "github ping", kind: "github", header: gh, event: "ping", file: "github_ping.json", want: ""},
		{name: "gitlab push", kind: "gitlab", header: gl, event: "Push Hook", file: "gitlab_push.json",
			want: "**John Smith** pushed 4 commits to [mike/diaspora](http://example.com/mike/diaspora) `master`\n- [`b6568db`](http://example.com/mike/diaspora/commit/b6568db1bc1dcd7f8b4d5a946b0b91f9dacd7327) Update Catalan translation to e38cb41.\n- [`da15608`](http://example.com/mike/diaspora/commit/da1560886d4f094c3e6c9ef40349f7d38b5d27d7) fixed readme\n- and 2 more"},
		{name: "gitlab tag push", kind: "gitlab", header: gl, event: "Tag Push Hook", file: "gitlab_tag_push.json",
			want: "**John Smith** pushed tag `v1.0.0` to [jsmith/example](http://example.com/jsmith/example)"},
		{name: "gitlab merge request", kind: "gitlab", header: gl, event: "Merge Request Hook", file: "gitlab_merge_request.json",
			want: "**Alex Garcia** opened merge request [!16 Add input validation to booking form](http://gitlab.example.com/flightjs/flight-management/-/merge_requests/16) in flightjs/flight-management"},
		{name: "gitlab issue", kind: "gitlab", header: gl, event: "Issue Hook", file: "gitlab_issue.json",
			want: "**Administrator** opened issue [#23 New API: create/update/delete file](http://example.com/diaspora/issues/23) in gitlabhq/gitlab-test"},
		{name: "gitlab note on mr", kind: "gitlab", header: gl, event: "Note Hook", file: "gitlab_note.json",
			want: "**Administrator** commented on [merge request !1 Tempora et eos debitis quae laborum et.](http://example.com/gitlab-org/gitlab-test/merge_requests/1#note_1244) in gitlab-org/gitlab-test\n> This MR needs work."},
		{name: "gitlab note on issue", kind: "gitlab", header: gl, event: "Note Hook", file: "gitlab_note_issue.json",
			want: "**Administrator** commented on [issue #17 test](http://example.com/gitlab-org/gitlab-test/issues/17#note_1241) in gitlab-org/gitlab-test\n> Hello world"},
		{name: "gitlab pipeline", kind: "gitlab", header: gl, event: "Pipeline Hook", file: "gitlab_pipeline.json",
			want: "✅ Pipeline [#31](http://example.com/gitlab-org/gitlab-test/-/pipelines/31) success on `master` in gitlab-org/gitlab-test"},
		{name: "sentry event alert", kind: "sentry", header: se, event: "event_alert", file: "sentry_event_alert.json",
			want: "🔴 **ReferenceError: heck is not defined** ([open in Sentry](https://sentry.io/organizations/test-org/issues/1117540176/events/e4874d664c3540c1a32eab185f12c5ab/))\nRule: Very Important Alert!"},
		{name: "sentry metric alert", kind: "sentry", header: se, event: "metric_alert", file: "sentry_metric_alert.json",
			want: "**Resolved: Too many errors** (resolved) ([open in Sentry](https://sentry.io/organizations/baz/alerts/1/))\n1000 events in the last 10 minutes\\nFilter: level:error"},
		{name: "sentry issue", kind: "sentry", header: se, event: "issue", file: "sentry_issue.json",
			want: "Issue created: [Error generated with event\\_id: 495d375a-1df6-45c0-9890-34dae8e1b6a4(Priority: HIGH)](https://example-org.sentry.io/issues/1234567890/) in python"},
		{name: "sentry error", kind: "sentry", header: se, event: "error", file: "sentry_error.json",
			want: "Error: [ReferenceError: blooopy is not defined](https://sentry.io/organizations/test-org/issues/1170820242/events/bb78c1407cea4519aa397afc059c793d/)"},
		{name: "sentry legacy", kind: "sentry", file: "sentry_legacy_plugin.json",
			want: "**\\[error\\] Front End**: [ReferenceError: heck is not defined](https://test-org.sentry.io/issues/1117540176/?referrer=webhooks_plugin)\n`?(<anonymous>)`"},
		{name: "slack alertmanager", kind: "slack", file: "slack_alertmanager.json",
			want: "**[\\[FIRING:1\\] HighErrorRate (critical)](http://alertmanager.example.com:9093/#/alerts?receiver=slack-notifications)**"},
		{name: "slack grafana", kind: "slack", file: "slack_grafana.json",
			want: "**[\\[FIRING:1\\]  (val1)](http://localhost/alerting/list)**\n**Firing**\n\nValue: [no value]\nLabels:\n - alertname = alert1\n - lbl1 = val1\nAnnotations:\n - ann1 = annv1\nSilence: http://localhost/alerting/silence/new?alertmanager=grafana&matcher=alertname%3Dalert1&matcher=lbl1%3Dval1\n_Grafana v12.0.0_"},
		{name: "slack uptime kuma", kind: "", file: "slack_uptimekuma_rich.json",
			want: "[My Website] [🔴 Down] timeout of 48000ms exceeded\n**My Website**\n**Message**\n[My Website] [🔴 Down] timeout of 48000ms exceeded\n**Time (UTC)**\n2026-11-14 10:00:00"},

		// events we do not post, and bodies we cannot read
		{name: "github unknown event", kind: "github", header: gh, event: "star", body: `{"action":"created"}`, want: ""},
		{name: "github closed issue action we skip", kind: "github", header: gh, event: "issues", body: `{"action":"labeled"}`, want: ""},
		{name: "github cancelled workflow", kind: "github", header: gh, event: "workflow_run", body: `{"action":"completed","workflow_run":{"conclusion":"cancelled"}}`, want: ""},
		{name: "gitlab unknown event", kind: "gitlab", header: gl, event: "Job Hook", body: `{}`, want: ""},
		{name: "gitlab push without commits", kind: "gitlab", header: gl, event: "Push Hook", body: `{"after":"da15","ref":"refs/heads/x"}`, want: ""},
		{name: "sentry comment", kind: "sentry", header: se, event: "comment", body: `{}`, want: ""},
		{name: "github invalid json", kind: "github", header: gh, event: "push", body: `{`, fails: true},
		{name: "slack invalid json", kind: "slack", body: `[1,`, fails: true},
		{name: "slack empty", kind: "slack", body: `{}`, fails: true},
		{name: "slack blank text", kind: "", body: `{"text":"  ","attachments":[{}]}`, fails: true},
		{name: "sentry legacy without message", kind: "sentry", body: `{"level":"error"}`, fails: true},

		// more of each formatter
		{name: "github deleted branch", kind: "github", header: gh, event: "push",
			body: `{"ref":"refs/heads/old","deleted":true,"sender":{"login":"ada"},"repository":{"full_name":"a/b","html_url":"https://g.io/a/b"}}`,
			want: "**ada** deleted branch `old` in [a/b](https://g.io/a/b)"},
		{name: "github tag", kind: "github", header: gh, event: "push",
			body: `{"ref":"refs/tags/v2","commits":[{"id":"1"}],"sender":{"login":"ada"},"repository":{"full_name":"a/b","html_url":"https://g.io/a/b"}}`,
			want: "**ada** pushed tag `v2` to [a/b](https://g.io/a/b)"},
		{name: "github new branch", kind: "github", header: gh, event: "push",
			body: `{"ref":"refs/heads/new","sender":{"login":"ada"},"repository":{"full_name":"a/b","html_url":"https://g.io/a/b"}}`,
			want: "**ada** created branch `new` in [a/b](https://g.io/a/b)"},
		{name: "github six commits", kind: "github", header: gh, event: "push",
			body: `{"ref":"refs/heads/m","sender":{"login":"ada"},"repository":{"full_name":"a/b","html_url":"https://g.io/a/b"},"commits":[` +
				`{"id":"aaaaaaaaa1","url":"https://g.io/1","message":"one\nmore lines"},{"id":"a2","url":"https://g.io/2","message":"two"},` +
				`{"id":"a3","url":"https://g.io/3","message":"three"},{"id":"a4","url":"https://g.io/4","message":"four"},` +
				`{"id":"a5","url":"https://g.io/5","message":"five"},{"id":"a6","url":"https://g.io/6","message":"six"}]}`,
			want: "**ada** pushed 6 commits to [a/b](https://g.io/a/b) `m`\n- [`aaaaaaa`](https://g.io/1) one\n- [`a2`](https://g.io/2) two\n- [`a3`](https://g.io/3) three\n- [`a4`](https://g.io/4) four\n- [`a5`](https://g.io/5) five\n- and 1 more"},
		{name: "github failed workflow", kind: "github", header: gh, event: "workflow_run",
			body: `{"action":"completed","repository":{"full_name":"a/b"},"workflow_run":{"name":"ci","conclusion":"failure","head_branch":"m","html_url":"https://g.io/r/1"}}`,
			want: "❌ Workflow **ci** failure on `m` in a/b ([run](https://g.io/r/1))"},
		{name: "a title cannot break the link", kind: "github", header: gh, event: "issues",
			body: `{"action":"closed","issue":{"number":3,"title":"x](https://evil.io) **y` + "`" + `","html_url":"https://g.io/i/3"},"sender":{"login":"ada"},"repository":{"full_name":"a/b"}}`,
			want: "**ada** closed issue [#3 x\\](https://evil.io) \\*\\*y\\`](https://g.io/i/3) in a/b"},
		{name: "github long comment", kind: "github", header: gh, event: "issue_comment",
			body: `{"action":"created","issue":{"number":1,"title":"t"},"comment":{"html_url":"https://g.io/c","body":"line one\r\nline two\r\n\r\nsecond paragraph"},"sender":{"login":"ada"},"repository":{"full_name":"a/b"}}`,
			want: "**ada** commented on [#1 t](https://g.io/c) in a/b\n> line one\n> line two"},
		{name: "github empty comment", kind: "github", header: gh, event: "issue_comment",
			body: `{"action":"created","issue":{"number":1,"title":"t"},"comment":{"html_url":"https://g.io/c","body":" "},"sender":{"login":"ada"},"repository":{"full_name":"a/b"}}`,
			want: "**ada** commented on [#1 t](https://g.io/c) in a/b"},
		{name: "github comment over 300 runes", kind: "github", header: gh, event: "issue_comment",
			body: `{"action":"created","issue":{"number":1,"title":"t"},"comment":{"html_url":"https://g.io/c","body":"` + strings.Repeat("é", 310) + `"},"sender":{"login":"ada"},"repository":{"full_name":"a/b"}}`,
			want: "**ada** commented on [#1 t](https://g.io/c) in a/b\n> " + strings.Repeat("é", 300)},
		{name: "slack link without title", kind: "slack", body: `{"attachments":[{"title_link":"https://x.io/a b"}]}`, want: "**https://x.io/a%20b**"},
		{name: "gitlab deleted branch", kind: "gitlab", header: gl, event: "Push Hook",
			body: `{"user_name":"Ada","after":"0000000000000000000000000000000000000000","ref":"refs/heads/old","project":{"path_with_namespace":"a/b","web_url":"https://l.io/a/b"}}`,
			want: "**Ada** deleted branch `old` in [a/b](https://l.io/a/b)"},
		{name: "gitlab failed pipeline without url", kind: "gitlab", header: gl, event: "Pipeline Hook",
			body: `{"object_attributes":{"id":7,"status":"failed","ref":"main"},"project":{"path_with_namespace":"a/b","web_url":"https://l.io/a/b"}}`,
			want: "❌ Pipeline [#7](https://l.io/a/b/-/pipelines/7) failed on `main` in a/b"},
		{name: "gitlab canceled pipeline", kind: "gitlab", header: gl, event: "Pipeline Hook", body: `{"object_attributes":{"status":"canceled"}}`, want: ""},

		// slack markup
		{name: "mrkdwn", kind: "slack",
			body: `{"text":"<https://x.io/a|the *site*> and <https://x.io/b> &lt;b&gt; &amp; *bold* **already bold** ~gone~ ~~twice~~ <!subteam^S1|@ops>"}`,
			want: "[the \\*site\\*](https://x.io/a) and https://x.io/b <b> & **bold** **already bold** ~~gone~~ ~~twice~~ @ops"},
		{name: "already bold untouched", kind: "slack", body: `{"text":"**Firing** now"}`, want: "**Firing** now"},
		{name: "mentions become text", kind: "slack",
			body: `{"text":"hi <!channel> <!here> <!everyone> <@12> <<@3>> &lt;@4&gt;"}`,
			want: "hi @channel @here @everyone @12 @3 @4"},
		{name: "mentions in a github title", kind: "github", header: gh, event: "issues",
			body: `{"action":"opened","issue":{"number":1,"title":"<!here> <@1>","html_url":"https://g.io/i/1"},"sender":{"login":"ada"},"repository":{"full_name":"a/b"}}`,
			want: "**ada** opened issue [#1 @here @1](https://g.io/i/1) in a/b"},
		{name: "attachment with only fallback", kind: "slack", body: `{"attachments":[{"fallback":"*down* <https://x.io|x>","color":"danger"}]}`,
			want: "**down** [x](https://x.io)"},
		{name: "attachment in full", kind: "slack",
			body: `{"attachments":[{"pretext":"pre","title":"T","text":"body","fields":[{"title":"Env","value":"prod"},{"title":"","value":"v"}],"image_url":"https://x.io/i.png","footer":"foot","fallback":"unused"}]}`,
			want: "pre\n**T**\nbody\n**Env**: prod\nv\nhttps://x.io/i.png\n_foot_"},
		{name: "top level blocks", kind: "slack",
			body: `{"blocks":[{"type":"section","text":{"type":"mrkdwn","text":"*hi*"}},{"type":"context","elements":[{"type":"mrkdwn","text":"ctx"},{"type":"image","image_url":"x"}]},{"type":"divider"}]}`,
			want: "**hi**\nctx"},

		// a known event without the fields its line is built from posts nothing
		{name: "github push {}", kind: "github", header: gh, event: "push", body: `{}`, want: ""},
		{name: "github pr without a title", kind: "github", header: gh, event: "pull_request", body: `{"action":"opened","sender":{"login":"ada"},"repository":{"full_name":"a/b"}}`, want: ""},
		{name: "gitlab tag push {}", kind: "gitlab", header: gl, event: "Tag Push Hook", body: `{}`, want: ""},
		{name: "gitlab note {}", kind: "gitlab", header: gl, event: "Note Hook", body: `{}`, want: ""},
		{name: "sentry event alert {}", kind: "sentry", header: se, event: "event_alert", body: `{}`, want: ""},
		{name: "sentry metric alert {}", kind: "sentry", header: se, event: "metric_alert", body: `{}`, want: ""},
		{name: "sentry issue {}", kind: "sentry", header: se, event: "issue", body: `{}`, want: ""},
		{name: "sentry error {}", kind: "sentry", header: se, event: "error", body: `{}`, want: ""},

		// only http and https become links
		{name: "javascript: url", kind: "github", header: gh, event: "pull_request",
			body: `{"action":"opened","pull_request":{"number":5,"title":"t","html_url":"javascript:alert%281%29"},"sender":{"login":"ada"},"repository":{"full_name":"a/b"}}`,
			want: "**ada** opened pull request #5 t in a/b"},
		{name: "data: url", kind: "slack", body: `{"attachments":[{"title":"t","title_link":"data:text/html,x"}]}`, want: "**t**"},
		{name: "slack data: link", kind: "slack", body: `{"text":"<data:text/html,x|t>"}`, want: "t"},
		{name: "upper case HTTPS", kind: "slack", body: `{"attachments":[{"title":"t","title_link":"HTTPS://x.io"}]}`, want: "**[t](HTTPS://x.io)**"},
		{name: "empty url", kind: "sentry", header: se, event: "error", body: `{"data":{"error":{"title":"t","web_url":""}}}`, want: "Error: t"},
		{name: "javascript: commit url", kind: "github", header: gh, event: "push",
			body: `{"ref":"refs/heads/m","sender":{"login":"ada"},"repository":{"full_name":"a/b","html_url":"https://g.io/a/b"},"commits":[{"id":"abc","url":"javascript:x","message":"m"}]}`,
			want: "**ada** pushed 1 commit to [a/b](https://g.io/a/b) `m`\n- `abc` m"},

		// payload text cannot add a link or break a code span
		{name: "repo name with a link", kind: "github", header: gh, event: "pull_request",
			body: `{"action":"opened","pull_request":{"number":5,"title":"t","html_url":"https://g.io/pr/5"},"sender":{"login":"ada"},"repository":{"full_name":"a/b](http://evil) [x"}}`,
			want: "**ada** opened pull request [#5 t](https://g.io/pr/5) in a/b\\](http://evil) \\[x"},
		{name: "branch with a backtick", kind: "github", header: gh, event: "push",
			body: `{"ref":"refs/heads/a` + "`" + ` [x](http://evil)","sender":{"login":"ada"},"repository":{"full_name":"a/b","html_url":"https://g.io/a/b"}}`,
			want: "**ada** created branch `a' [x](http://evil)` in [a/b](https://g.io/a/b)"},
		{name: "commit title with marks", kind: "gitlab", header: gl, event: "Push Hook",
			body: `{"user_name":"Ada","ref":"refs/heads/m","project":{"path_with_namespace":"a/b","web_url":"https://l.io/a/b"},"commits":[{"id":"abc","url":"https://l.io/c","title":"**x [y](http://evil)"}]}`,
			want: "**Ada** pushed 1 commit to [a/b](https://l.io/a/b) `m`\n- [`abc`](https://l.io/c) \\*\\*x \\[y\\](http://evil)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := []byte(c.body)
			if c.file != "" {
				var err error
				if body, err = os.ReadFile("testdata/hooks/" + c.file); err != nil {
					t.Fatal(err)
				}
			}
			h := http.Header{}
			if c.header != "" {
				h.Set(c.header, c.event)
			}
			got, err := formatHook(c.kind, h, body)
			if c.fails {
				if err == nil {
					t.Fatalf("no error, got %q", got)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %q, %v\nwant %q", got, err, c.want)
			}
		})
	}
}

// newHook makes a webhook in channel and returns its id, token and bot user.
func newHook(t *testing.T, srv *httptest.Server, admin, channel, secret string) (id, token, userID string) {
	t.Helper()
	code, out := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": channel, "name": "CI", "secret": secret})
	if code != 201 {
		t.Fatalf("create webhook: %d %v", code, out)
	}
	return out["id"].(string), out["token"].(string), out["user_id"].(string)
}

// hookPost posts body to path with headers and returns the status and the body.
func hookPost(t *testing.T, srv *httptest.Server, path string, body []byte, headers ...string) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+path, bytes.NewReader(body))
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

// lastMessages returns the newest messages of a channel, oldest first.
func lastMessages(t *testing.T, srv *httptest.Server, token, channel string) []map[string]any {
	t.Helper()
	code, out := call(t, srv, "GET", "/api/channels/"+channel+"/messages", token, nil)
	if code != 200 {
		t.Fatalf("messages: %d %v", code, out)
	}
	var list []map[string]any
	for _, m := range out["messages"].([]any) {
		list = append(list, m.(map[string]any))
	}
	return list
}

func TestHookAdmin(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	general := channels(t, srv, admin)["general"]["id"].(string)
	bob, bobID := join(t, srv, admin, "bob@example.com")

	code, out := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": general, "name": " CI ", "secret": ""})
	if code != 201 || out["name"] != "CI" || out["has_secret"] != false || out["channel_id"] != general || len(out["token"].(string)) != 43 {
		t.Fatalf("create: %d %v", code, out)
	}
	id, token := out["id"].(string), out["token"].(string)
	if _, _, signed := newHook(t, srv, admin, general, "s3cret-s3cret-16"); signed == "" {
		t.Fatal("no bot user")
	}
	// the bot user is in the user list as a bot
	_, users := call(t, srv, "GET", "/api/users", admin, nil)
	bots := 0
	for _, u := range users["users"].([]any) {
		if u.(map[string]any)["display_name"] == "CI" && u.(map[string]any)["bot"] == true {
			bots++
		}
	}
	if bots != 2 {
		t.Fatalf("bot users: %d %v", bots, users)
	}

	code, out = call(t, srv, "GET", "/api/admin/webhooks", admin, nil)
	list := out["webhooks"].([]any)
	if code != 200 || len(list) != 2 || list[0].(map[string]any)["has_secret"] != false || list[1].(map[string]any)["has_secret"] != true {
		t.Fatalf("list: %d %v", code, out)
	}
	for _, h := range list {
		for _, k := range []string{"token", "secret", "token_hash"} {
			if _, ok := h.(map[string]any)[k]; ok {
				t.Fatalf("list has %q: %v", k, h)
			}
		}
	}

	// a new token: the old url stops working
	code, out = call(t, srv, "POST", "/api/admin/webhooks/"+id+"/token", admin, nil)
	fresh, _ := out["token"].(string)
	if code != 200 || fresh == "" || fresh == token {
		t.Fatalf("token: %d %v", code, out)
	}
	if code, _, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"x"}`)); code != 404 {
		t.Fatalf("old token: %d", code)
	}
	if code, body, _ := hookPost(t, srv, "/hooks/"+fresh, []byte(`{"text":"x"}`)); code != 200 || body != "ok" {
		t.Fatalf("new token: %d %s", code, body)
	}

	if code, _ := call(t, srv, "DELETE", "/api/admin/webhooks/"+id, admin, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if code, _, _ := hookPost(t, srv, "/hooks/"+fresh, []byte(`{"text":"x"}`)); code != 404 {
		t.Fatalf("deleted webhook posts: %d", code)
	}

	// members get what RequireAdmin gives them
	for _, r := range [][2]string{{"GET", "/api/admin/webhooks"}, {"POST", "/api/admin/webhooks"}, {"POST", "/api/admin/webhooks/" + id + "/token"}, {"DELETE", "/api/admin/webhooks/" + id}} {
		if code, out := call(t, srv, r[0], r[1], bob, map[string]any{"channel_id": general, "name": "x"}); code != 403 || out["error"] != "forbidden" {
			t.Fatalf("member %v: %d %v", r, code, out)
		}
	}

	_, dm := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	bobs := createChannel(t, srv, bob, "bobs", "private")
	ws2, _ := db.Workspaces().Create(t.Context(), "other")
	other, _ := db.Users().Create(t.Context(), ws2, "o@example.com", "O", "", "x", "admin")
	otherChannel, _ := db.Channels().Create(t.Context(), ws2, "public", "elsewhere", other.ID)
	otherHook, _ := db.Channels().CreateHook(t.Context(), ws2, otherChannel, "X", []byte("other hash"), nil, other.ID)
	otherID := strconv.FormatInt(otherHook.ID, 10)
	for _, c := range []struct {
		body map[string]any
		code int
	}{
		{map[string]any{"channel_id": dm["id"], "name": "x"}, 400},
		{map[string]any{"channel_id": general, "name": strings.Repeat("é", 81)}, 400},
		{map[string]any{"channel_id": general, "name": "  "}, 400},
		{map[string]any{"channel_id": general, "name": "a‮b"}, 400},
		{map[string]any{"channel_id": general, "name": "x", "secret": strings.Repeat("s", 257)}, 400},
		{map[string]any{"name": "x"}, 400},
		{map[string]any{"channel_id": strconv.FormatInt(otherChannel, 10), "name": "x"}, 404},
		{map[string]any{"channel_id": bobs, "name": "x"}, 404},
		{map[string]any{"channel_id": "999999", "name": "x"}, 404},
	} {
		if code, out := call(t, srv, "POST", "/api/admin/webhooks", admin, c.body); code != c.code {
			t.Fatalf("%v: %d %v", c.body, code, out)
		}
	}
	for _, r := range [][2]string{{"POST", "/api/admin/webhooks/" + otherID + "/token"}, {"DELETE", "/api/admin/webhooks/" + otherID},
		{"POST", "/api/admin/webhooks/999999/token"}, {"DELETE", "/api/admin/webhooks/999999"}, {"DELETE", "/api/admin/webhooks/" + id}} {
		if code, out := call(t, srv, r[0], r[1], admin, nil); code != 404 {
			t.Fatalf("%v: %d %v", r, code, out)
		}
	}
}

func TestHookReceive(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, botID := newHook(t, srv, admin, general, "")

	// no Origin and no session: CrossOriginProtection lets a server's POST through
	if code, body, h := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"deploy *done* <!here>"}`)); code != 200 || body != "ok" || !strings.HasPrefix(h.Get("Content-Type"), "text/plain") {
		t.Fatalf("post: %d %q %v", code, body, h)
	}
	msgs := lastMessages(t, srv, admin, general)
	last := msgs[len(msgs)-1]
	if last["user_id"] != botID || last["body"] != "deploy **done** @here" {
		t.Fatalf("message: %v", last)
	}

	form := url.Values{"payload": {`{"text":"from a form"}`}}.Encode()
	if code, body, _ := hookPost(t, srv, "/hooks/"+token+"/slack", []byte(form), "Content-Type", "application/x-www-form-urlencoded"); code != 200 || body != "ok" {
		t.Fatalf("form: %d %s", code, body)
	}
	ping, _ := os.ReadFile("testdata/hooks/github_ping.json")
	if code, body, _ := hookPost(t, srv, "/hooks/"+token+"/github", ping, "X-GitHub-Event", "ping"); code != 200 || body != "ignored" {
		t.Fatalf("ping: %d %s", code, body)
	}
	msgs = lastMessages(t, srv, admin, general)
	if last := msgs[len(msgs)-1]; last["body"] != "from a form" || len(msgs) != 2 {
		t.Fatalf("after ping: %d %v", len(msgs), last)
	}

	for _, c := range []struct {
		path, body, code string
	}{
		{"/hooks/nope", `{"text":"x"}`, "not_found"},
		{"/hooks/" + token + "/jira", `{"text":"x"}`, "not_found"},
		{"/hooks/" + token, `{"text":`, "invalid_input"},
		{"/hooks/" + token, `{}`, "invalid_input"},
	} {
		code, body, _ := hookPost(t, srv, c.path, []byte(c.body))
		if !strings.Contains(body, `"error":"`+c.code+`"`) || code != map[string]int{"not_found": 404, "invalid_input": 400}[c.code] {
			t.Fatalf("%s %s: %d %s", c.path, c.body, code, body)
		}
	}
	if code, body, _ := hookPost(t, srv, "/hooks/"+token, bytes.Repeat([]byte("x"), 1<<20+1)); code != 413 || !strings.Contains(body, "too_large") {
		t.Fatalf("big body: %d %s", code, body)
	}
}

func TestHookSignature(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "s3cret-s3cret-16")
	sign := func(b []byte) string {
		m := hmac.New(sha256.New, []byte("s3cret-s3cret-16"))
		m.Write(b)
		return hex.EncodeToString(m.Sum(nil))
	}
	read := func(f string) []byte {
		b, err := os.ReadFile("testdata/hooks/" + f)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	push, pipeline, alert, legacy := read("github_push.json"), read("gitlab_pipeline.json"), read("sentry_event_alert.json"), read("sentry_legacy_plugin.json")
	for _, c := range []struct {
		name, kind string
		body       []byte
		headers    []string
		code       int
	}{
		{"github good", "github", push, []string{"X-GitHub-Event", "push", "X-Hub-Signature-256", "sha256=" + sign(push)}, 200},
		{"github bad", "github", push, []string{"X-GitHub-Event", "push", "X-Hub-Signature-256", "sha256=" + sign([]byte("x"))}, 401},
		{"github without sha256=", "github", push, []string{"X-GitHub-Event", "push", "X-Hub-Signature-256", sign(push)}, 401},
		{"github missing", "github", push, []string{"X-GitHub-Event", "push"}, 401},
		{"gitlab good", "gitlab", pipeline, []string{"X-Gitlab-Event", "Pipeline Hook", "X-Gitlab-Token", "s3cret-s3cret-16"}, 200},
		{"gitlab bad", "gitlab", pipeline, []string{"X-Gitlab-Event", "Pipeline Hook", "X-Gitlab-Token", "s3cre"}, 401},
		{"sentry good", "sentry", alert, []string{"Sentry-Hook-Resource", "event_alert", "Sentry-Hook-Signature", sign(alert)}, 200},
		{"sentry bad", "sentry", alert, []string{"Sentry-Hook-Resource", "event_alert", "Sentry-Hook-Signature", sign(push)}, 401},
		{"sentry legacy cannot sign", "sentry", legacy, []string{"Sentry-Hook-Signature", sign(legacy)}, 401},
		{"slack cannot sign", "slack", []byte(`{"text":"hi"}`), nil, 401},
	} {
		code, body, _ := hookPost(t, srv, "/hooks/"+token+"/"+c.kind, c.body, c.headers...)
		if code != c.code || code == 401 && !strings.Contains(body, `"error":"bad_signature"`) || code == 200 && body != "ok" {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
	// github and sentry sign the body alone: a replay with new unsigned headers is a duplicate
	for _, c := range []struct {
		kind    string
		body    []byte
		headers []string
	}{
		{"github", push, []string{"X-GitHub-Event", "push", "X-Hub-Signature-256", "sha256=" + sign(push), "X-GitHub-Delivery", "new"}},
		{"sentry", alert, []string{"Sentry-Hook-Resource", "event_alert", "Sentry-Hook-Signature", sign(alert), "Sentry-Hook-Timestamp", "1"}},
	} {
		if code, b, _ := hookPost(t, srv, "/hooks/"+token+"/"+c.kind, c.body, c.headers...); code != 200 || b != "duplicate" {
			t.Errorf("%s replay: %d %s", c.kind, code, b)
		}
	}
}

func TestHookRateLimit(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	if code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"webhook.per_s": 1}); code != 200 {
		t.Fatalf("settings: %d %v", code, out)
	}
	_, token, _ := newHook(t, srv, admin, general, "")
	before := len(lastMessages(t, srv, admin, general))
	if code, body, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"one"}`)); code != 200 {
		t.Fatalf("first: %d %s", code, body)
	}
	code, body, h := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"two"}`))
	if wait, _ := strconv.Atoi(h.Get("Retry-After")); code != 429 || wait < 1 || !strings.Contains(body, `"error":"too_many_writes"`) {
		t.Fatalf("second: %d %s %v", code, body, h)
	}
	if after := len(lastMessages(t, srv, admin, general)); after != before+1 {
		t.Fatalf("messages: %d then %d", before, after)
	}
}

func TestHookSecretClosesUnsignedKinds(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "s3cret-s3cret-16")
	before := len(lastMessages(t, srv, admin, general))
	for _, path := range []string{"/hooks/" + token, "/hooks/" + token + "/slack"} {
		code, body, _ := hookPost(t, srv, path, []byte(`{"text":"hi"}`), "X-Hub-Signature-256", "sha256=00", "X-Gitlab-Token", "s3cret-s3cret-16")
		if code != 401 || !strings.Contains(body, `"error":"bad_signature"`) {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	if n := len(lastMessages(t, srv, admin, general)); n != before {
		t.Fatalf("unsigned kinds posted: %d then %d", before, n)
	}
	push := []byte(`{"ref":"refs/heads/m","sender":{"login":"ada"},"repository":{"full_name":"a/b"}}`)
	m := hmac.New(sha256.New, []byte("s3cret-s3cret-16"))
	m.Write(push)
	code, body, _ := hookPost(t, srv, "/hooks/"+token+"/github", push, "X-GitHub-Event", "push", "X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil)))
	if code != 200 || body != "ok" || len(lastMessages(t, srv, admin, general)) != before+1 {
		t.Fatalf("signed github: %d %s", code, body)
	}
}

func TestHookNoMention(t *testing.T) {
	inputs := []string{"<@2>", `<@2\>`, `<\@2>`, `\<@2>`, "<<@2>>", "<@2|x>", "&lt;@2&gt;", "&#60;@2&#62;", "&#x3c;@2&#x3e;",
		`<!channel\>`, "<!here|here>", "<!everyone>", "< @2>", "<@ 2>",
		// mixes: escapes in escapes, and links a client drops and joins its text around
		`<<\<@2\>>>`, `&lt;<\@2&gt;\>`, `\\<\\@2\\>`, "[<](javascript:x)@2>", "<![](javascript:x)@2>", "<@1[](javascript:x)2>", "**<**!here>"}
	gh, gl, se := "X-GitHub-Event", "X-Gitlab-Event", "Sentry-Hook-Resource"
	repo := `"repository":{"full_name":"$S","html_url":"https://g.io/a/b"},"sender":{"login":"$S"}`
	project := `"user_name":"$S","user":{"name":"$S"},"project":{"path_with_namespace":"$S","web_url":"https://l.io/a/b"}`
	payloads := []struct{ kind, header, event, body string }{
		{"", "", "", `{"text":"$S"}`},
		{"slack", "", "", `{"text":"$S <https://x.io|$S>","blocks":[{"type":"header","text":{"type":"plain_text","text":"$S"}},` +
			`{"type":"section","text":{"type":"mrkdwn","text":"$S"},"fields":[{"type":"mrkdwn","text":"$S"}]},{"type":"context","elements":[{"type":"mrkdwn","text":"$S"}]}],` +
			`"attachments":[{"pretext":"$S","title":"$S","title_link":"https://x.io","text":"$S","fields":[{"title":"$S","value":"$S"}],"footer":"$S"},{"fallback":"$S"}]}`},
		{"github", gh, "push", `{"ref":"refs/heads/$S",` + repo + `,"commits":[{"id":"$S","url":"https://g.io/c","message":"$S"}]}`},
		{"github", gh, "push", `{"ref":"refs/heads/$S","deleted":true,` + repo + `}`},
		{"github", gh, "push", `{"ref":"refs/tags/$S",` + repo + `}`},
		{"github", gh, "push", `{"ref":"refs/heads/$S",` + repo + `}`},
		{"github", gh, "pull_request", `{"action":"opened","pull_request":{"number":1,"title":"$S","html_url":"https://g.io/p"},` + repo + `}`},
		{"github", gh, "issues", `{"action":"opened","issue":{"number":1,"title":"$S","html_url":"https://g.io/i"},` + repo + `}`},
		{"github", gh, "issue_comment", `{"action":"created","issue":{"number":1,"title":"$S"},"comment":{"html_url":"https://g.io/c","body":"$S"},` + repo + `}`},
		{"github", gh, "release", `{"action":"published","release":{"name":"$S","html_url":"https://g.io/r"},` + repo + `}`},
		{"github", gh, "workflow_run", `{"action":"completed","workflow_run":{"name":"$S","conclusion":"$S","head_branch":"$S","html_url":"https://g.io/r"},` + repo + `}`},
		{"gitlab", gl, "Push Hook", `{"ref":"refs/heads/$S",` + project + `,"commits":[{"id":"$S","url":"https://l.io/c","title":"$S"}]}`},
		{"gitlab", gl, "Push Hook", `{"ref":"refs/heads/$S","after":"0000",` + project + `}`},
		{"gitlab", gl, "Tag Push Hook", `{"ref":"refs/tags/$S",` + project + `}`},
		{"gitlab", gl, "Merge Request Hook", `{"object_attributes":{"action":"open","iid":1,"title":"$S","url":"https://l.io/m"},` + project + `}`},
		{"gitlab", gl, "Issue Hook", `{"object_attributes":{"action":"open","iid":1,"title":"$S","url":"https://l.io/i"},` + project + `}`},
		{"gitlab", gl, "Note Hook", `{"object_attributes":{"noteable_type":"MergeRequest","note":"$S","url":"https://l.io/n"},"merge_request":{"iid":1,"title":"$S"},` + project + `}`},
		{"gitlab", gl, "Note Hook", `{"object_attributes":{"noteable_type":"Issue","note":"$S","url":"https://l.io/n"},"issue":{"iid":1,"title":"$S"},` + project + `}`},
		{"gitlab", gl, "Note Hook", `{"object_attributes":{"noteable_type":"$S","note":"$S","url":"https://l.io/n"},` + project + `}`},
		{"gitlab", gl, "Pipeline Hook", `{"object_attributes":{"id":1,"status":"failed","ref":"$S"},` + project + `}`},
		{"sentry", "", "", `{"level":"$S","project_name":"$S","message":"$S","url":"https://s.io","culprit":"$S"}`},
		{"sentry", se, "event_alert", `{"data":{"event":{"title":"$S","web_url":"https://s.io"},"triggered_rule":"$S"}}`},
		{"sentry", se, "metric_alert", `{"action":"$S","data":{"description_title":"$S","description_text":"$S","web_url":"https://s.io"}}`},
		{"sentry", se, "issue", `{"action":"$S","data":{"issue":{"title":"$S","web_url":"https://s.io","project":{"slug":"$S"}}}}`},
		{"sentry", se, "error", `{"data":{"error":{"title":"$S","web_url":"https://s.io"}}}`},
	}
	for _, in := range inputs {
		js, _ := json.Marshal(in)
		for _, p := range payloads {
			h := http.Header{}
			if p.header != "" {
				h.Set(p.header, p.event)
			}
			got, err := formatHook(p.kind, h, []byte(strings.ReplaceAll(p.body, "$S", string(js[1:len(js)-1]))))
			if err != nil || got == "" {
				t.Fatalf("%q %s %s: %q %v", in, p.kind, p.event, got, err)
			}
			if users, channel, here := markdown.Mentions(markdown.Parse(got)); len(users) != 0 || channel || here {
				t.Errorf("%q %s %s: %q mentions %v %v %v", in, p.kind, p.event, got, users, channel, here)
			}
		}
	}
}

func TestHookPaths(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	before := len(lastMessages(t, srv, admin, general))
	for _, r := range [][2]string{{"GET", "/hooks/" + token}, {"PUT", "/hooks/" + token}, {"DELETE", "/hooks/" + token},
		{"POST", "/hooks/" + token + "/github/extra"}, {"GET", "/hooks/"}, {"POST", "/hooks/"}} {
		code, body, _, err := advPost(srv, r[0], r[1], []byte(`{"text":"x"}`))
		if err != nil || code != 404 || !strings.Contains(body, `"error":"not_found"`) {
			t.Errorf("%s %s: %d %.80s %v", r[0], r[1], code, body, err)
		}
	}
	if n := len(lastMessages(t, srv, admin, general)); n != before {
		t.Fatalf("posted: %d then %d", before, n)
	}
	// the media type is matched without case and parameters
	form := url.Values{"payload": {`{"text":"form in caps"}`}}.Encode()
	for _, ct := range []string{"Application/X-WWW-Form-Urlencoded", "application/x-www-form-urlencoded; charset=UTF-8"} {
		if code, body, _ := hookPost(t, srv, "/hooks/"+token, []byte(form), "Content-Type", ct); code != 200 || body != "ok" {
			t.Errorf("%s: %d %s", ct, code, body)
		}
		if msgs := lastMessages(t, srv, admin, general); msgs[len(msgs)-1]["body"] != "form in caps" {
			t.Errorf("%s: stored %v", ct, msgs[len(msgs)-1]["body"])
		}
	}
}

func TestHookRawJSONAsForm(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	ct := "application/x-www-form-urlencoded"
	last := func() any {
		if msgs := lastMessages(t, srv, admin, general); len(msgs) > 0 {
			return msgs[len(msgs)-1]["body"]
		}
		return nil
	}

	if code, body, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"hi"}`), "Content-Type", ct); code != 200 || body != "ok" || last() != "hi" {
		t.Fatalf("raw json as form: %d %s %v", code, body, last())
	}
	pr, _ := os.ReadFile("testdata/hooks/github_pull_request_opened.json")
	if code, body, _ := hookPost(t, srv, "/hooks/"+token+"/github", pr, "X-GitHub-Event", "pull_request"); code != 200 || body != "ok" {
		t.Fatalf("github json: %d %s", code, body)
	}
	want := last()
	if code, body, _ := hookPost(t, srv, "/hooks/"+token+"/github", pr, "X-GitHub-Event", "pull_request", "Content-Type", ct); code != 200 || body != "ok" || last() != want {
		t.Fatalf("github raw json as form: %d %s %v", code, body, last())
	}
	before := len(lastMessages(t, srv, admin, general))
	for _, b := range []string{"payload=", "a=b"} {
		if code, body, _ := hookPost(t, srv, "/hooks/"+token, []byte(b), "Content-Type", ct); code != 400 {
			t.Errorf("%s: %d %s", b, code, body)
		}
	}
	if n := len(lastMessages(t, srv, admin, general)); n != before {
		t.Fatalf("posted: %d then %d", before, n)
	}

	_, signed, _ := newHook(t, srv, admin, general, "s3cret-s3cret-16")
	m := hmac.New(sha256.New, []byte("s3cret-s3cret-16"))
	m.Write(pr)
	if code, body, _ := hookPost(t, srv, "/hooks/"+signed+"/github", pr, "X-GitHub-Event", "pull_request", "Content-Type", ct,
		"X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil))); code != 200 || body != "ok" {
		t.Fatalf("signed raw json as form: %d %s", code, body)
	}
}

// Requests that fail the signature do not use the bucket: someone with the url
// but not the secret cannot keep the sender's real posts out.
func TestHookBadSignatureKeepsBucket(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	if code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"webhook.per_s": 1}); code != 200 {
		t.Fatalf("settings: %d %v", code, out)
	}
	_, token, _ := newHook(t, srv, admin, general, "s3cret-s3cret-16")
	body := []byte(`{"text":"hi"}`)
	for range 5 {
		if code, b, _ := hookPost(t, srv, "/hooks/"+token+"/gitlab", body, "X-Gitlab-Token", "nope"); code != 401 {
			t.Fatalf("bad: %d %s", code, b)
		}
	}
	if code, b, _ := hookPost(t, srv, "/hooks/"+token+"/gitlab", body, "X-Gitlab-Token", "s3cret-s3cret-16"); code != 200 {
		t.Fatalf("good after bad ones: %d %s", code, b)
	}
}

// Bad signatures have a small bucket per webhook and address: past 30 that address gets 429.
func TestHookBadSignatureLimit(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "s3cret-s3cret-16")
	body := []byte(`{"text":"hi"}`)
	for range 30 {
		if code, b, _ := hookPost(t, srv, "/hooks/"+token+"/gitlab", body, "X-Gitlab-Token", "nope"); code != 401 {
			t.Fatalf("bad: %d %s", code, b)
		}
	}
	for _, secret := range []string{"nope", "s3cret-s3cret-16"} {
		code, b, h := hookPost(t, srv, "/hooks/"+token+"/gitlab", body, "X-Gitlab-Token", secret)
		if code != 429 || h.Get("Retry-After") == "" {
			t.Fatalf("%s after 30 bad: %d %s", secret, code, b)
		}
	}
}

// A plain secret needs 16 characters when set; a short one already saved still works.
func TestHookShortSecret(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	code, out := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": general, "name": "x", "secret": "short"})
	if code != 400 || out["error"] != "invalid_input" {
		t.Fatalf("short on create: %d %v", code, out)
	}
	id, token, _ := newHook(t, srv, admin, general, "s3cret-s3cret-16")
	if _, err := db.DB().Exec("UPDATE webhooks SET secret = 'short' WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if code, out := call(t, srv, "PATCH", "/api/admin/webhooks/"+id, admin, map[string]any{"secret": "short"}); code != 400 {
		t.Fatalf("short on update: %d %v", code, out)
	}
	if code, out := call(t, srv, "PATCH", "/api/admin/webhooks/"+id, admin, map[string]any{"name": "renamed"}); code != 200 {
		t.Fatalf("rename with a short saved secret: %d %v", code, out)
	}
	if code, b, _ := hookPost(t, srv, "/hooks/"+token+"/gitlab", []byte(`{"text":"hi"}`), "X-Gitlab-Token", "short"); code != 200 {
		t.Fatalf("saved short secret: %d %s", code, b)
	}
}

// A duplicate is answered before the bucket, so it costs no token.
func TestHookDuplicateKeepsBucket(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	if code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"webhook.per_s": 2}); code != 200 {
		t.Fatalf("settings: %d %v", code, out)
	}
	_, token, _ := newHook(t, srv, admin, general, "")
	for _, c := range []struct{ key, want string }{{"k1", "ok"}, {"k1", "duplicate"}, {"k1", "duplicate"}, {"k2", "ok"}} {
		if code, b, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"hi"}`), "Idempotency-Key", c.key); code != 200 || b != c.want {
			t.Fatalf("%s: %d %s, want %s", c.key, code, b, c.want)
		}
	}
}

// A delivery id seen before posts nothing; the same id on another webhook does.
func TestHookDuplicateDelivery(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, a, _ := newHook(t, srv, admin, general, "")
	_, b, _ := newHook(t, srv, admin, general, "")
	before := len(lastMessages(t, srv, admin, general))
	push, err := os.ReadFile("testdata/hooks/github_push.json")
	if err != nil {
		t.Fatal(err)
	}
	gh := func(id string) []string { return []string{"X-GitHub-Event", "push", "X-GitHub-Delivery", id} }
	for _, c := range []struct {
		path   string
		header []string
		want   string
	}{
		{a + "/github", gh("d1"), "ok"},
		{a + "/github", gh("d1"), "duplicate"},
		{b + "/github", gh("d1"), "ok"},
		{a + "/github", gh(strings.Repeat("x", 129)), "ok"},
		{a + "/github", gh(strings.Repeat("x", 129)), "ok"},
		{a, []string{"Idempotency-Key", "k1"}, "ok"},
		{a, []string{"Idempotency-Key", "k1"}, "duplicate"},
		{a, []string{"webhook-id", "k1"}, "duplicate"},
		// only github's own kind reads its header
		{a, []string{"X-GitHub-Delivery", "d1"}, "ok"},
		{a, nil, "ok"},
		{a, nil, "ok"},
	} {
		body := []byte(`{"text":"hi"}`)
		if strings.HasSuffix(c.path, "/github") {
			body = push
		}
		if code, got, _ := hookPost(t, srv, "/hooks/"+c.path, body, c.header...); code != 200 || got != c.want {
			t.Errorf("%s %v: %d %s, want %s", c.path, c.header, code, got, c.want)
		}
	}
	if n := len(lastMessages(t, srv, admin, general)) - before; n != 8 {
		t.Errorf("%d messages, want 8", n)
	}
}

func TestDeliveries(t *testing.T) {
	now := time.Now()
	d := newDeliveries()
	d.now = func() time.Time { return now }
	if !d.first(1, "a") || d.first(1, "a") || !d.first(2, "a") {
		t.Fatal("first twice, or one webhook's id blocked another")
	}
	d.forget(1, "a")
	if !d.first(1, "a") {
		t.Fatal("forgotten id still seen")
	}
	now = now.Add(25 * time.Hour)
	if !d.first(1, "a") {
		t.Fatal("a day old id still seen")
	}
	// a full ring drops its oldest; a webhook filling its ring leaves the others alone
	d.perHook = 3
	d.first(3, "x")
	for _, id := range []string{"b", "c", "d", "e"} {
		d.first(4, id)
	}
	if d.first(3, "x") || !d.first(4, "b") || d.first(4, "e") || len(d.hooks[4].at) != 3 {
		t.Fatalf("ring: %d", len(d.hooks[4].at))
	}
}

func TestHookUpdate(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	general := channels(t, srv, admin)["general"]["id"].(string)
	ci := createChannel(t, srv, admin, "ci", "public")
	id, token, user := newHook(t, srv, admin, general, "")
	path := "/api/admin/webhooks/" + id

	code, out := call(t, srv, "PATCH", path, admin, map[string]any{"name": " Deploys ", "channel_id": ci, "secret": "s3cret-s3cret-16"})
	if code != 200 || out["name"] != "Deploys" || out["channel_id"] != ci || out["has_secret"] != true || out["token"] != nil {
		t.Fatalf("update: %d %v", code, out)
	}
	// the url stays, posts go to the new channel and need the secret now
	if c, body, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"x"}`)); c != 401 {
		t.Fatalf("unsigned after secret: %d %s", c, body)
	}
	if code, out = call(t, srv, "PATCH", path, admin, map[string]any{"secret": ""}); code != 200 || out["has_secret"] != false || out["name"] != "Deploys" {
		t.Fatalf("take secret off: %d %v", code, out)
	}
	if c, body, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"moved"}`)); c != 200 {
		t.Fatalf("post: %d %s", c, body)
	}
	if got := lastMessages(t, srv, admin, ci); len(got) != 1 || got[0]["body"] != "moved" || got[0]["user_id"] != user {
		t.Fatalf("ci messages: %v", got)
	}
	var name string
	db.DB().QueryRow("SELECT display_name FROM users WHERE id = ?", user).Scan(&name)
	if name != "Deploys" {
		t.Fatalf("bot name: %q", name)
	}

	old := createChannel(t, srv, admin, "old", "public")
	db.DB().Exec("UPDATE channels SET archived_at = 1 WHERE id = ?", old)
	otherAdmin, _ := advOther(t, db)
	bob, _ := join(t, srv, admin, "bob@example.com")
	for _, c := range []struct {
		name  string
		token string
		path  string
		body  map[string]any
		code  int
	}{
		{"blank name", admin, path, map[string]any{"name": " "}, 400},
		{"long secret", admin, path, map[string]any{"secret": strings.Repeat("x", 257)}, 400},
		{"archived channel", admin, path, map[string]any{"channel_id": old}, 400},
		{"unknown channel", admin, path, map[string]any{"channel_id": "999999"}, 404},
		{"unknown webhook", admin, "/api/admin/webhooks/999999", map[string]any{"name": "x"}, 404},
		{"another workspace", otherAdmin, path, map[string]any{"name": "x"}, 404},
		{"not an admin", bob, path, map[string]any{"name": "x"}, 403},
	} {
		if code, out := call(t, srv, "PATCH", c.path, c.token, c.body); code != c.code {
			t.Errorf("%s: %d %v", c.name, code, out)
		}
	}
}

// GitLab's signing token: Standard Webhooks, hmac of id.timestamp.body.
func TestHookGitLabSigningToken(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	general := channels(t, srv, admin)["general"]["id"].(string)
	key := []byte("0123456789abcdef0123456789abcdef")
	secret := "whsec_" + base64.StdEncoding.EncodeToString(key)
	_, token, _ := newHook(t, srv, admin, general, secret)
	body, err := os.ReadFile("testdata/hooks/gitlab_pipeline.json")
	if err != nil {
		t.Fatal(err)
	}
	sign := func(id, ts string, b []byte) string {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(id + "." + ts + "."))
		m.Write(b)
		return "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
	}
	now := strconv.FormatInt(time.Now().Unix(), 10)
	old := strconv.FormatInt(time.Now().Add(-6*time.Minute).Unix(), 10)
	for i, c := range []struct {
		name   string
		id, ts string
		sig    string
		code   int
	}{
		{"good", "a", now, sign("a", now, body), 200},
		{"one of several", "b", now, "v1,AAAA " + sign("b", now, body), 200},
		{"other body", "c", now, sign("c", now, []byte("{}")), 401},
		{"id swapped", "d", now, sign("x", now, body), 401},
		{"6 minutes old", "e", old, sign("e", old, body), 401},
		{"no id", "", now, sign("", now, body), 401},
		{"bad timestamp", "f", "soon", sign("f", "soon", body), 401},
	} {
		h := []string{"X-Gitlab-Event", "Pipeline Hook", "Webhook-Signature", c.sig, "Webhook-Timestamp", c.ts}
		if c.id != "" {
			h = append(h, "Webhook-Id", c.id)
		}
		if code, b, _ := hookPost(t, srv, "/hooks/"+token+"/gitlab", body, h...); code != c.code {
			t.Errorf("%d %s: %d %s", i, c.name, code, b)
		}
	}
	// a resend keeps the id: it is a duplicate, not a second message, also with
	// an unsigned delivery header added to look new
	h := []string{"X-Gitlab-Event", "Pipeline Hook", "Webhook-Signature", sign("a", now, body), "Webhook-Timestamp", now, "Webhook-Id", "a"}
	for _, extra := range [][]string{nil, {"X-GitHub-Delivery", "new"}, {"Idempotency-Key", "new"}} {
		if code, b, _ := hookPost(t, srv, "/hooks/"+token+"/gitlab", body, append(h, extra...)...); code != 200 || b != "duplicate" {
			t.Errorf("resend %v: %d %s", extra, code, b)
		}
	}
	// the secret token still works for hooks made the old way
	_, plain, _ := newHook(t, srv, admin, general, "s3cret-s3cret-16")
	if code, b, _ := hookPost(t, srv, "/hooks/"+plain+"/gitlab", body, "X-Gitlab-Event", "Pipeline Hook", "X-Gitlab-Token", "s3cret-s3cret-16"); code != 200 {
		t.Errorf("secret token: %d %s", code, b)
	}
	// a hook with both tokens in GitLab still checks the secret token it saved
	if code, b, _ := hookPost(t, srv, "/hooks/"+plain+"/gitlab", body, "X-Gitlab-Event", "Pipeline Hook", "X-Gitlab-Token", "s3cret-s3cret-16",
		"Webhook-Signature", "v1,AAAA", "Webhook-Timestamp", now); code != 200 {
		t.Errorf("secret token with a signature too: %d %s", code, b)
	}
}

// The v1 and v2a examples of the Standard Webhooks spec.
func TestStandardSignedSpec(t *testing.T) {
	const (
		ep   = "ep_2fVZdC8Kx9TR4ZoCqHWt3NnLgRb"
		pub  = "whpk_uWKK13PfwqyOgrqT0OrWKcS2uVD7e89+oUKnkoPjx7w="
		old  = "whpk_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
		sig  = "v2a,kG9XaxZjAEpKB8KeQQb5G1Xp73YH5Rf5gxoWe7cg1kYMiyspdtZXe9w+dAwKeOurAwxfqmlOG/QR4m9s37DzAg=="
		body = `{"type":"contact.created","timestamp":"2022-11-03T20:26:10.344522Z","data":{"id":"1f81eb52-5198-4599-803e-771906343485"}}`
	)
	at := time.Unix(1674087231, 0)
	for _, c := range []struct {
		name, secret, sig, body string
		now                     time.Time
		want                    bool
	}{
		{"v2a", ep + " " + pub, sig, body, at, true},
		{"second key, after other signatures", ep + " " + old + " " + pub, "v1,abc v2a v2a,AAAA v2a,! " + sig, body, at, true},
		{"other endpoint", "ep_other " + pub, sig, body, at, false},
		{"other key", ep + " " + old, sig, body, at, false},
		{"other body", ep + " " + pub, sig, body + " ", at, false},
		{"old", ep + " " + pub, sig, body, at.Add(6 * time.Minute), false},
		{"as v1a", ep + " " + pub, strings.Replace(sig, "v2a", "v1a", 1), body, at, false},
		{"no endpoint id", pub, sig, body, at, false},
	} {
		h := http.Header{}
		h.Set("Webhook-Id", "msg_2KWPBgLlAfxdpx2AI54pPJ85f4W")
		h.Set("Webhook-Timestamp", "1674087231")
		h.Set("Webhook-Signature", c.sig)
		if got := standardSigned(c.secret, h, []byte(c.body), c.now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	// a public key is known to anyone, so it must not pass as an hmac key or a token
	secret := ep + " " + pub
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(body))
	sum := hex.EncodeToString(m.Sum(nil))
	h := http.Header{}
	h.Set("X-Hub-Signature-256", "sha256="+sum)
	h.Set("X-Gitlab-Token", secret)
	h.Set("Sentry-Hook-Resource", "issue")
	h.Set("Sentry-Hook-Signature", sum)
	for _, kind := range []string{"github", "gitlab", "sentry", "standard", ""} {
		if hookSigned(kind, &secret, h, []byte(body)) {
			t.Errorf("%q passed with the public key", kind)
		}
	}
	for s, ok := range map[string]bool{
		secret: true, secret + " " + old: true, "plain": false, "a-plain-secret-16": true, "whsec_x": true,
		pub: false, pub + " " + ep: false, "a.b " + pub: false, ep + " whpk_AAAA": false, ep + " x " + pub: false,
	} {
		if msg := hookInvalid(1, "n", s); (msg == "") != ok {
			t.Errorf("%s: %q", s, msg)
		}
	}
}

// The test vector of the Standard Webhooks libraries: our check matches theirs.
func TestStandardSignedVector(t *testing.T) {
	h := http.Header{}
	h.Set("Webhook-Id", "msg_p5jXN8AQM9LWM0D4loKWxJek")
	h.Set("Webhook-Timestamp", "1614265330")
	h.Set("Webhook-Signature", "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=")
	at := time.Unix(1614265330, 0)
	if !standardSigned("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw", h, []byte(`{"test": 2432232314}`), at) {
		t.Fatal("vector does not verify")
	}
	if standardSigned("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw", h, []byte(`{"test": 2432232315}`), at) {
		t.Fatal("other body verifies")
	}
}

func TestStandardHook(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"data", `{"type":"user.created","timestamp":"2026-12-02T10:00:00Z","data":{"name":"Ada *x*","id":7,"admin":true,"url":"https://x.co/u/7","tags":["a"],"meta":{"a":1},"gone":null,"blank":" "}}`,
			"**user.created**\n- admin: true\n- id: 7\n- name: Ada \\*x\\*\n- url: https://x.co/u/7"},
		{"squashed", `{"type":"invoice.paid","timestamp":"t","amount":12.5}`, "**invoice.paid**\n- amount: 12.5"},
		{"data not an object", `{"type":"ping","data":"x"}`, "**ping**"},
		{"long value", `{"type":"t","data":{"v":"` + strings.Repeat("é", 120) + `"}}`, "**t**\n- v: " + strings.Repeat("é", 100) + "…"},
		{"type escaped", `{"type":"a_b*c"}`, "**a\\_b\\*c**"},
	} {
		if got, err := standardHook(nil, []byte(c.body)); err != nil || got != c.want {
			t.Errorf("%s: %q %v\nwant %q", c.name, got, err, c.want)
		}
	}
	many := `{"type":"t","data":{`
	for i := range 15 {
		many += fmt.Sprintf(`"k%02d":%d,`, i, i)
	}
	if got, _ := standardHook(nil, []byte(strings.TrimSuffix(many, ",")+"}}")); strings.Count(got, "\n- ") != 10 {
		t.Errorf("more than 10 fields: %q", got)
	}
	for _, body := range []string{`[1]`, `{"data":{}}`, `{"type":" "}`, `{"type":3}`} {
		if _, err := standardHook(nil, []byte(body)); err == nil {
			t.Errorf("%s: no error", body)
		}
	}
}

// /standard checks the v1 signature with any secret, like GitLab's signing token.
func TestHookStandardKind(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	general := channels(t, srv, admin)["general"]["id"].(string)
	key := []byte("0123456789abcdef0123456789abcdef")
	_, token, _ := newHook(t, srv, admin, general, "whsec_"+base64.StdEncoding.EncodeToString(key))
	body := []byte(`{"type":"order.paid","data":{"total":"12 EUR"}}`)
	now := strconv.FormatInt(time.Now().Unix(), 10)
	m := hmac.New(sha256.New, key)
	m.Write([]byte("msg_1." + now + "."))
	m.Write(body)
	sig := "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
	h := []string{"Webhook-Id", "msg_1", "Webhook-Timestamp", now, "Webhook-Signature", sig}
	if code, b, _ := hookPost(t, srv, "/hooks/"+token+"/standard", body, h...); code != 200 || b != "ok" {
		t.Fatalf("signed: %d %s", code, b)
	}
	if got := lastMessages(t, srv, admin, general); got[len(got)-1]["body"] != "**order.paid**\n- total: 12 EUR" {
		t.Fatalf("message: %v", got[len(got)-1]["body"])
	}
	if code, b, _ := hookPost(t, srv, "/hooks/"+token+"/standard", body, h...); code != 200 || b != "duplicate" {
		t.Errorf("again: %d %s", code, b)
	}
	if code, b, _ := hookPost(t, srv, "/hooks/"+token+"/standard", body, "Webhook-Id", "msg_2", "Webhook-Timestamp", now); code != 401 {
		t.Errorf("unsigned: %d %s", code, b)
	}
}

// Posts sent at once each hold a bad signature token, so they cannot all pass the gate.
func TestHookBadSignatureAtOnce(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "s3cret-s3cret-16")
	// the bodies stay open until every post is past the gate
	var wg sync.WaitGroup
	var bad atomic.Int32
	writers := make([]*io.PipeWriter, 80)
	for i := range writers {
		pr, pw := io.Pipe()
		writers[i] = pw
		wg.Go(func() {
			req, _ := http.NewRequest("POST", srv.URL+"/hooks/"+token+"/gitlab", pr)
			req.Header.Set("X-Gitlab-Token", "nope")
			if resp, err := http.DefaultClient.Do(req); err == nil {
				if resp.StatusCode == 401 {
					bad.Add(1)
				}
				resp.Body.Close()
			}
		})
	}
	time.Sleep(500 * time.Millisecond)
	for _, pw := range writers {
		go func() { pw.Write([]byte(`{"text":"hi"}`)); pw.Close() }()
	}
	wg.Wait()
	if n := bad.Load(); n > 31 {
		t.Fatalf("%d bad signatures were checked", n)
	}
}

func TestBadSigKeyGroupsIPv6(t *testing.T) {
	key := func(hook int64, addr string) int64 {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = addr
		return badSigKey(hook, r)
	}
	if key(1, "[2001:db8::1]:1") != key(1, "[2001:db8::ffff]:2") {
		t.Fatal("one /64 got two buckets")
	}
	if key(1, "[2001:db8::1]:1") == key(1, "[2001:db8:0:1::1]:1") || key(1, "10.0.0.1:1") == key(1, "10.0.0.2:1") {
		t.Fatal("two clients share a bucket")
	}
	if key(1, "10.0.0.1:1") == key(2, "10.0.0.1:1") {
		t.Fatal("two webhooks share a bucket")
	}
}

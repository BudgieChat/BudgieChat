package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// hookFormat turns one webhook request into a message body. "" means the
// event is not one we post.
type hookFormat func(h http.Header, body []byte) (string, error)

// hookFormats is keyed by the last part of /hooks/{token}/{kind}.
var hookFormats = map[string]hookFormat{"": slackHook, "slack": slackHook, "github": githubHook, "gitlab": gitlabHook,
	"sentry": sentryHook, "standard": standardHook}

// mentionForm matches the stored mentions with any < > around them, so the
// replacement cannot leave a new <@1> behind, as <<@1>> would.
var mentionForm = regexp.MustCompile(`<+(@\d+|!channel|!here|!everyone)>+`)

// mentionStart is a < that a parser could still read as the start of a mention:
// before @ or !, an escape, or a link that a client drops and joins.
var mentionStart = regexp.MustCompile(`<+([@!\\\[\]])`)

// formatHook runs the kind's formatter; a webhook never mentions anyone.
func formatHook(kind string, h http.Header, body []byte) (string, error) {
	s, err := hookFormats[kind](h, body)
	s = mentionForm.ReplaceAllStringFunc(s, func(m string) string { return "@" + strings.Trim(m, "<>@!") })
	return mentionStart.ReplaceAllString(s, "$1"), err
}

var escaper = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "\r", " ", "\n", " ")

// esc keeps sender text from closing the link or the bold it sits in.
func esc(s string) string { return escaper.Replace(s) }

var codeFix = strings.NewReplacer("`", "'", "\r", " ", "\n", " ")

// code makes s safe inside a `code span`.
func code(s string) string { return codeFix.Replace(s) }

// isHTTP: only http and https urls become links.
func isHTTP(u string) bool {
	u = strings.ToLower(u)
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}

// need is s, or "" when one of the parts the line is built from is blank.
func need(s string, parts ...string) string {
	for _, p := range parts {
		if strings.TrimSpace(p) == "" {
			return ""
		}
	}
	return s
}

var urlFix = strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29", "\n", "")

// link is [text](url); the text alone without a url, the url alone without text.
func link(text, url string) string {
	switch {
	case !isHTTP(url):
		return esc(text)
	case text == "":
		return urlFix.Replace(url)
	}
	return "[" + esc(text) + "](" + urlFix.Replace(url) + ")"
}

// wrap puts a mark around s, if there is an s.
func wrap(mark, s string) string {
	if s == "" {
		return ""
	}
	return mark + s + mark
}

// quote is the first paragraph of s, cut at 300 runes, as a > quote.
func quote(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")), "\n\n")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300])
	}
	if s == "" {
		return ""
	}
	return "\n> " + strings.ReplaceAll(s, "\n", "\n> ")
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

type commit struct{ id, url, title string }

// pushText is the push line of github and gitlab, n counts commits the list left out too.
func pushText(who, repo, url, branch string, n int, commits []commit) string {
	lines := []string{fmt.Sprintf("**%s** pushed %s to %s `%s`", esc(who), plural(n, "commit"), link(repo, url), code(branch))}
	for i, c := range commits {
		if i == 5 {
			break
		}
		title, _, _ := strings.Cut(c.title, "\n")
		id := fmt.Sprintf("`%.7s`", code(c.id))
		if isHTTP(c.url) {
			id = "[" + id + "](" + urlFix.Replace(c.url) + ")"
		}
		lines = append(lines, "- "+id+" "+esc(title))
	}
	if n > min(len(commits), 5) {
		lines = append(lines, fmt.Sprintf("- and %d more", n-min(len(commits), 5)))
	}
	return strings.Join(lines, "\n")
}

// refName splits refs/heads/x and refs/tags/x.
func refName(ref string) (name, kind string) {
	if t, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
		return t, "tag"
	}
	return strings.TrimPrefix(ref, "refs/heads/"), "branch"
}

// Slack

var (
	slackLink   = regexp.MustCompile(`<([^<>|]*)(?:\|([^<>]*))?>`)
	slackBold   = regexp.MustCompile(`\*\*[^*\n]+\*\*|\*[^*\n]+\*`)
	slackStrike = regexp.MustCompile(`~~[^~\n]+~~|~[^~\n]+~`)
	entities    = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")
)

// doubled turns *x* into **x** and leaves **x** as it is.
func doubled(mark string) func(string) string {
	return func(m string) string {
		if strings.HasPrefix(m, mark+mark) {
			return m
		}
		return mark + m + mark
	}
}

// marks is Slack's bold, strike and escapes in ours, for text outside <links>.
// ponytail: a *bold* around a <link> stays single; scan the whole line if senders do that
func marks(s string) string {
	s = slackBold.ReplaceAllStringFunc(s, doubled("*"))
	return entities.Replace(slackStrike.ReplaceAllStringFunc(s, doubled("~")))
}

// mrkdwn is Slack's markup in ours. A link's label is plain text.
func mrkdwn(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range slackLink.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(marks(s[last:m[0]]))
		last = m[1]
		target, labeled := s[m[2]:m[3]], m[4] >= 0
		switch {
		case labeled && (strings.HasPrefix(target, "!") || strings.HasPrefix(target, "@")):
			// <!subteam^ID|@team> is its label
			b.WriteString(esc(entities.Replace(s[m[4]:m[5]])))
		case strings.HasPrefix(target, "!") || strings.HasPrefix(target, "@"):
			b.WriteString(s[m[0]:m[1]]) // <!here> is left for formatHook
		case labeled:
			b.WriteString(link(entities.Replace(s[m[4]:m[5]]), entities.Replace(target)))
		default:
			b.WriteString(urlFix.Replace(entities.Replace(target)))
		}
	}
	b.WriteString(marks(s[last:]))
	return strings.TrimSpace(b.String())
}

// plain is Slack plain text, like a title, made safe for bold or link text.
func plain(s string) string { return esc(strings.TrimSpace(entities.Replace(s))) }

// slackText is a text object or a plain string; any other shape is empty.
type slackText string

func (t *slackText) UnmarshalJSON(b []byte) error {
	var o struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(b, &o) != nil {
		json.Unmarshal(b, (*string)(t))
		return nil
	}
	*t = slackText(o.Text)
	return nil
}

type slackBlock struct {
	Type     string      `json:"type"`
	Text     slackText   `json:"text"`
	Fields   []slackText `json:"fields"`
	Elements []slackText `json:"elements"`
}

func blockLines(blocks []slackBlock) []string {
	var out []string
	for _, b := range blocks {
		switch b.Type {
		case "header":
			out = append(out, wrap("**", plain(string(b.Text))))
		case "section":
			out = append(out, mrkdwn(string(b.Text)))
			for _, f := range b.Fields {
				out = append(out, mrkdwn(string(f)))
			}
		case "context":
			for _, e := range b.Elements {
				out = append(out, mrkdwn(string(e)))
			}
		}
	}
	return out
}

// nonEmpty drops the empty parts.
func nonEmpty(parts []string) []string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func slackHook(_ http.Header, body []byte) (string, error) {
	var p struct {
		Text        string       `json:"text"`
		Blocks      []slackBlock `json:"blocks"`
		Attachments []struct {
			Pretext   string       `json:"pretext"`
			Title     string       `json:"title"`
			TitleLink string       `json:"title_link"`
			Text      string       `json:"text"`
			Blocks    []slackBlock `json:"blocks"`
			Fields    []struct {
				Title string `json:"title"`
				Value string `json:"value"`
			} `json:"fields"`
			ImageURL string `json:"image_url"`
			Footer   string `json:"footer"`
			Fallback string `json:"fallback"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return "", errors.New("body is not valid json")
	}
	lines := append([]string{mrkdwn(p.Text)}, blockLines(p.Blocks)...)
	for _, a := range p.Attachments {
		title := strings.TrimSpace(entities.Replace(a.Title))
		part := []string{mrkdwn(a.Pretext), wrap("**", link(title, entities.Replace(a.TitleLink))), mrkdwn(a.Text)}
		part = append(part, blockLines(a.Blocks)...)
		for _, f := range a.Fields {
			t, v := wrap("**", plain(f.Title)), mrkdwn(f.Value)
			if t != "" && v != "" {
				t += ": "
			}
			part = append(part, t+v)
		}
		part = append(part, strings.TrimSpace(a.ImageURL), wrap("_", plain(a.Footer)))
		if part = nonEmpty(part); len(part) == 0 {
			part = []string{mrkdwn(a.Fallback)}
		}
		lines = append(lines, part...)
	}
	text := strings.Join(nonEmpty(lines), "\n")
	if text == "" {
		return "", errors.New("no text")
	}
	return text, nil
}

// GitHub

func githubHook(h http.Header, body []byte) (string, error) {
	type item struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		HTMLURL string `json:"html_url"`
		Merged  bool   `json:"merged"`
	}
	var p struct {
		Action  string `json:"action"`
		Ref     string `json:"ref"`
		Deleted bool   `json:"deleted"`
		Commits []struct {
			ID      string `json:"id"`
			URL     string `json:"url"`
			Message string `json:"message"`
		} `json:"commits"`
		Sender struct {
			Login string `json:"login"`
		} `json:"sender"`
		Repo struct {
			FullName string `json:"full_name"`
			HTMLURL  string `json:"html_url"`
		} `json:"repository"`
		PR      item `json:"pull_request"`
		Issue   item `json:"issue"`
		Comment struct {
			HTMLURL string `json:"html_url"`
			Body    string `json:"body"`
		} `json:"comment"`
		Release struct {
			Name    string `json:"name"`
			TagName string `json:"tag_name"`
			HTMLURL string `json:"html_url"`
		} `json:"release"`
		Workflow struct {
			Name string `json:"name"`
		} `json:"workflow"`
		Run struct {
			Name       string `json:"name"`
			Conclusion string `json:"conclusion"`
			HeadBranch string `json:"head_branch"`
			HTMLURL    string `json:"html_url"`
		} `json:"workflow_run"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return "", errors.New("body is not valid json")
	}
	login, who, repo := p.Sender.Login, "**"+esc(p.Sender.Login)+"**", esc(p.Repo.FullName)
	verbs := map[string]string{"opened": "opened", "reopened": "reopened", "closed": "closed", "ready_for_review": "marked ready for review"}
	switch event := h.Get("X-GitHub-Event"); {
	case event == "push":
		name, kind := refName(p.Ref)
		var commits []commit
		for _, c := range p.Commits {
			commits = append(commits, commit{c.ID, c.URL, c.Message})
		}
		full, ref := p.Repo.FullName, code(name)
		switch {
		case p.Deleted:
			return need(fmt.Sprintf("%s deleted %s `%s` in %s", who, kind, ref, link(full, p.Repo.HTMLURL)), login, full, name), nil
		case kind == "tag":
			return need(fmt.Sprintf("%s pushed tag `%s` to %s", who, ref, link(full, p.Repo.HTMLURL)), login, full, name), nil
		case len(commits) == 0:
			return need(fmt.Sprintf("%s created branch `%s` in %s", who, ref, link(full, p.Repo.HTMLURL)), login, full, name), nil
		}
		return need(pushText(login, full, p.Repo.HTMLURL, name, len(commits), commits), login, full, name), nil
	case event == "pull_request" && verbs[p.Action] != "":
		verb := verbs[p.Action]
		if p.Action == "closed" && p.PR.Merged {
			verb = "merged"
		}
		return need(fmt.Sprintf("%s %s pull request %s in %s", who, verb, link(fmt.Sprintf("#%d %s", p.PR.Number, p.PR.Title), p.PR.HTMLURL), repo), login, repo, p.PR.Title), nil
	case event == "issues" && verbs[p.Action] != "" && p.Action != "ready_for_review":
		return need(fmt.Sprintf("%s %s issue %s in %s", who, p.Action, link(fmt.Sprintf("#%d %s", p.Issue.Number, p.Issue.Title), p.Issue.HTMLURL), repo), login, repo, p.Issue.Title), nil
	case event == "issue_comment" && p.Action == "created":
		return need(fmt.Sprintf("%s commented on %s in %s", who, link(fmt.Sprintf("#%d %s", p.Issue.Number, p.Issue.Title), p.Comment.HTMLURL), repo)+quote(p.Comment.Body), login, repo, p.Issue.Title), nil
	case event == "release" && p.Action == "published":
		name := p.Release.Name
		if name == "" {
			name = p.Release.TagName
		}
		return need(fmt.Sprintf("%s published release %s in %s", who, link(name, p.Release.HTMLURL), repo), login, repo, name), nil
	case event == "workflow_run" && p.Action == "completed" && p.Run.Conclusion != "skipped" && p.Run.Conclusion != "cancelled":
		icon, name := "❌", p.Run.Name
		if p.Run.Conclusion == "success" {
			icon = "✅"
		}
		if name == "" {
			name = p.Workflow.Name
		}
		return need(fmt.Sprintf("%s Workflow **%s** %s on `%s` in %s (%s)", icon, esc(name), esc(p.Run.Conclusion), code(p.Run.HeadBranch), repo, link("run", p.Run.HTMLURL)),
			name, p.Run.HeadBranch, repo, p.Run.HTMLURL), nil
	}
	return "", nil
}

// GitLab

func gitlabHook(h http.Header, body []byte) (string, error) {
	var p struct {
		UserName string `json:"user_name"`
		User     struct {
			Name string `json:"name"`
		} `json:"user"`
		Ref     string `json:"ref"`
		After   string `json:"after"`
		Total   int    `json:"total_commits_count"`
		Commits []struct {
			ID      string `json:"id"`
			URL     string `json:"url"`
			Title   string `json:"title"`
			Message string `json:"message"`
		} `json:"commits"`
		Project struct {
			Path   string `json:"path_with_namespace"`
			WebURL string `json:"web_url"`
		} `json:"project"`
		Attrs struct {
			ID           int64  `json:"id"`
			IID          int64  `json:"iid"`
			Title        string `json:"title"`
			URL          string `json:"url"`
			Action       string `json:"action"`
			Note         string `json:"note"`
			NoteableType string `json:"noteable_type"`
			Status       string `json:"status"`
			Ref          string `json:"ref"`
		} `json:"object_attributes"`
		MR struct {
			IID   int64  `json:"iid"`
			Title string `json:"title"`
		} `json:"merge_request"`
		Issue struct {
			IID   int64  `json:"iid"`
			Title string `json:"title"`
		} `json:"issue"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return "", errors.New("body is not valid json")
	}
	path, url, a := p.Project.Path, p.Project.WebURL, p.Attrs
	repo := esc(path)
	who := "**" + esc(p.User.Name) + "**"
	verbs := map[string]string{"open": "opened", "reopen": "reopened", "close": "closed", "merge": "merged"}
	gone := strings.Trim(p.After, "0") == "" && p.After != ""
	switch event := h.Get("X-Gitlab-Event"); {
	case event == "Push Hook":
		name, _ := refName(p.Ref)
		var commits []commit
		for _, c := range p.Commits {
			if c.Title == "" {
				c.Title = c.Message
			}
			commits = append(commits, commit{c.ID, c.URL, c.Title})
		}
		n := max(p.Total, len(commits))
		switch {
		case n > 0:
			return need(pushText(p.UserName, path, url, name, n, commits), p.UserName, path, name), nil
		case gone:
			return need(fmt.Sprintf("**%s** deleted branch `%s` in %s", esc(p.UserName), code(name), link(path, url)), p.UserName, path, name), nil
		}
	case event == "Tag Push Hook":
		name, _ := refName(p.Ref)
		s := fmt.Sprintf("**%s** pushed tag `%s` to %s", esc(p.UserName), code(name), link(path, url))
		if gone {
			s = fmt.Sprintf("**%s** deleted tag `%s` in %s", esc(p.UserName), code(name), link(path, url))
		}
		return need(s, p.UserName, path, name), nil
	case event == "Merge Request Hook" && verbs[a.Action] != "":
		return need(fmt.Sprintf("%s %s merge request %s in %s", who, verbs[a.Action], link(fmt.Sprintf("!%d %s", a.IID, a.Title), a.URL), repo), p.User.Name, path, a.Title), nil
	case event == "Issue Hook" && verbs[a.Action] != "" && a.Action != "merge":
		return need(fmt.Sprintf("%s %s issue %s in %s", who, verbs[a.Action], link(fmt.Sprintf("#%d %s", a.IID, a.Title), a.URL), repo), p.User.Name, path, a.Title), nil
	case event == "Note Hook":
		on := strings.ToLower(a.NoteableType)
		switch a.NoteableType {
		case "MergeRequest":
			on = fmt.Sprintf("merge request !%d %s", p.MR.IID, p.MR.Title)
		case "Issue":
			on = fmt.Sprintf("issue #%d %s", p.Issue.IID, p.Issue.Title)
		}
		return need(fmt.Sprintf("%s commented on %s in %s", who, link(on, a.URL), repo)+quote(a.Note), p.User.Name, path, on), nil
	case event == "Pipeline Hook" && (a.Status == "success" || a.Status == "failed"):
		icon := "❌"
		if a.Status == "success" {
			icon = "✅"
		}
		if a.URL == "" {
			a.URL = fmt.Sprintf("%s/-/pipelines/%d", url, a.ID)
		}
		return need(fmt.Sprintf("%s Pipeline %s %s on `%s` in %s", icon, link(fmt.Sprintf("#%d", a.ID), a.URL), a.Status, code(a.Ref), repo), path, a.Ref), nil
	}
	return "", nil
}

// Sentry

func sentryHook(h http.Header, body []byte) (string, error) {
	type item struct {
		Title  string `json:"title"`
		WebURL string `json:"web_url"`
	}
	var p struct {
		Action string `json:"action"`
		Data   struct {
			Event item `json:"event"`
			Error item `json:"error"`
			Issue struct {
				item
				Project struct {
					Slug string `json:"slug"`
				} `json:"project"`
			} `json:"issue"`
			TriggeredRule string `json:"triggered_rule"`
			Title         string `json:"description_title"`
			Text          string `json:"description_text"`
			WebURL        string `json:"web_url"`
		} `json:"data"`
		// the legacy plugin
		Level       string `json:"level"`
		ProjectName string `json:"project_name"`
		Message     string `json:"message"`
		URL         string `json:"url"`
		Culprit     string `json:"culprit"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return "", errors.New("body is not valid json")
	}
	d := p.Data
	switch h.Get("Sentry-Hook-Resource") {
	case "":
		if p.Message == "" {
			return "", errors.New("no message")
		}
		s := fmt.Sprintf("**\\[%s\\] %s**: %s", esc(p.Level), esc(p.ProjectName), link(p.Message, p.URL))
		if p.Culprit != "" {
			s += "\n`" + code(p.Culprit) + "`"
		}
		return s, nil
	case "event_alert":
		s := fmt.Sprintf("🔴 **%s** (%s)", esc(d.Event.Title), link("open in Sentry", d.Event.WebURL))
		if d.TriggeredRule != "" {
			s += "\nRule: " + esc(d.TriggeredRule)
		}
		return need(s, d.Event.Title, d.Event.WebURL), nil
	case "metric_alert":
		s := fmt.Sprintf("**%s** (%s) (%s)", esc(d.Title), esc(p.Action), link("open in Sentry", d.WebURL))
		if d.Text != "" {
			s += "\n" + d.Text
		}
		return need(s, d.Title, p.Action, d.WebURL), nil
	case "issue":
		s := fmt.Sprintf("Issue %s: %s", esc(p.Action), link(d.Issue.Title, d.Issue.WebURL))
		if d.Issue.Project.Slug != "" {
			s += " in " + esc(d.Issue.Project.Slug)
		}
		return need(s, p.Action, d.Issue.Title), nil
	case "error":
		return need("Error: "+link(d.Error.Title, d.Error.WebURL), d.Error.Title), nil
	}
	return "", nil
}

// Standard Webhooks

// standardHook is a {type, timestamp, data} payload: the type in bold, then the
// plain fields of data, or of the top level when data is not there.
// ponytail: fields go in key order and nested ones are left out; a per-type
// formatter when a sender is worth it
func standardHook(_ http.Header, body []byte) (string, error) {
	var p map[string]json.RawMessage
	if err := json.Unmarshal(body, &p); err != nil {
		return "", errors.New("body is not a json object")
	}
	var typ string
	if json.Unmarshal(p["type"], &typ) != nil || strings.TrimSpace(typ) == "" {
		return "", errors.New("no type")
	}
	fields := p
	if raw, ok := p["data"]; ok {
		fields = nil
		json.Unmarshal(raw, &fields) // data that is no object has no fields to show
	} else {
		delete(fields, "type")
		delete(fields, "timestamp")
	}
	lines := []string{"**" + esc(typ) + "**"}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		var v any
		if json.Unmarshal(fields[k], &v) != nil {
			continue
		}
		var s string
		switch v := v.(type) {
		case string:
			s = v
		case float64, bool:
			s = string(fields[k])
		default:
			continue // objects, arrays and null
		}
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		if utf8.RuneCountInString(s) > 100 {
			s = string([]rune(s)[:100]) + "…"
		}
		val := esc(s)
		if isHTTP(s) {
			val = link("", s)
		}
		lines = append(lines, "- "+esc(k)+": "+val)
		if len(lines) == 11 {
			break
		}
	}
	return strings.Join(lines, "\n"), nil
}

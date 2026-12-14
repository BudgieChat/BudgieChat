package settings

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDefaultsFitTheirBounds(t *testing.T) {
	for key, d := range Registry {
		raw, _ := json.Marshal(d.Default)
		if v, err := d.parse(raw); err != nil || v != d.Default {
			t.Errorf("%s: default %v does not parse: %v", key, d.Default, err)
		}
	}
}

func TestParse(t *testing.T) {
	num := Def{Default: 10, Min: 1, Max: 20}
	tests := []struct {
		def  Def
		raw  string
		want any // nil means error
	}{
		{num, `5`, 5},
		{num, `1`, 1},
		{num, `20`, 20},
		{num, `0`, nil},
		{num, `21`, nil},
		{num, `5.5`, nil},
		{num, `"5"`, nil},
		{Def{Default: 1, Min: 0, Max: 5}, `null`, nil},
		{Registry["smtp.host"], `"smtp.gmail.com"`, "smtp.gmail.com"},
		{Registry["smtp.host"], `"smtp.gmail.com\r\nRCPT"`, nil},
		{Registry["smtp.host"], `"smtp gmail"`, nil},
		{Registry["smtp.from"], `"ada@example.com"`, "ada@example.com"},
		{Registry["smtp.from"], `"Ada <ada@example.com>"`, nil},
		{Registry["smtp.from"], `"ada"`, nil},
		{Registry["smtp.password"], `"abcd efgh ijkl mnop"`, "abcd efgh ijkl mnop"},
		{Registry["smtp.password"], `1`, nil},
		{Registry["smtp.username"], `"` + strings.Repeat("a", 255) + `"`, nil},
		{Registry["files.storage"], `"s3"`, "s3"},
		{Registry["files.storage"], `"ftp"`, nil},
		{Registry["s3.endpoint"], `"https://s3.eu-central-1.amazonaws.com"`, "https://s3.eu-central-1.amazonaws.com"},
		{Registry["s3.endpoint"], `"http://127.0.0.1:9000/"`, "http://127.0.0.1:9000/"},
		{Registry["s3.endpoint"], `"http://minio:9000"`, "http://minio:9000"},
		{Registry["s3.endpoint"], `"http://nas.local:9000"`, "http://nas.local:9000"},
		{Registry["s3.endpoint"], `"http://192.168.1.10:9000"`, "http://192.168.1.10:9000"},
		{Registry["s3.endpoint"], `"http://s3.amazonaws.com"`, nil},
		{Registry["s3.endpoint"], `"http://8.8.8.8:9000"`, nil},
		{Registry["s3.endpoint"], `"s3.amazonaws.com"`, nil},
		{Registry["s3.endpoint"], `"https://s3.amazonaws.com/bucket"`, nil},
		{Registry["s3.endpoint"], `"https://user:pw@s3.amazonaws.com"`, nil},
		{Registry["s3.endpoint"], `"https://s3.amazonaws.com#x"`, nil},
		{Registry["push.relay_key"], `"bdg_ABCDEFGHIJKLMNOPQRSTUVWXYZ"`, "bdg_ABCDEFGHIJKLMNOPQRSTUVWXYZ"},
		{Registry["push.relay_key"], `""`, ""},
		{Registry["push.relay_key"], `"ABCDEFGHIJKLMNOPQRSTUVWXYZ"`, nil},
		{Registry["push.relay_key"], `"bdg_"`, nil},
		{Registry["push.relay_key"], `"bdg_AB CD"`, nil},
		{Registry["push.relay_key"], `"bdg_ABCD\r\nX-Evil: 1"`, nil},
		{Registry["s3.bucket"], `"budgie-files"`, "budgie-files"},
		{Registry["s3.bucket"], `"ab"`, nil},
		{Registry["s3.bucket"], `"My_Bucket"`, nil},
	}
	for _, tt := range tests {
		got, err := tt.def.parse([]byte(tt.raw))
		if tt.want == nil {
			if err == nil {
				t.Errorf("%s: want error, got %v", tt.raw, got)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("%s: got %v %v, want %v", tt.raw, got, err, tt.want)
		}
	}
}

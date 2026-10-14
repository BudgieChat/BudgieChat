package settings

import (
	"encoding/json"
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
	enum := Def{Default: "a", Enum: []string{"a", "b"}}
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
		{enum, `"b"`, "b"},
		{enum, `"c"`, nil},
		{enum, `1`, nil},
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

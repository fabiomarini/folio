package main

import (
	"reflect"
	"testing"

	"github.com/fabiomarini/folio"
)

func TestParsePages(t *testing.T) {
	cases := []struct {
		spec  string
		total int
		want  []int
		err   bool
	}{
		{"", 3, []int{1, 2, 3}, false},
		{"1", 3, []int{1}, false},
		{"2-3", 3, []int{2, 3}, false},
		{"1-2,3", 3, []int{1, 2, 3}, false},
		{"3,1,2", 3, []int{1, 2, 3}, false}, // de-duped + sorted
		{"1-1", 3, []int{1}, false},
		{"5-2", 5, []int{2, 3, 4, 5}, false}, // reversed range normalized
		{"0", 3, nil, true},                  // out of range (low)
		{"4", 3, nil, true},                  // out of range (high)
		{"abc", 3, nil, true},                // not a number
	}
	for _, c := range cases {
		got, err := parsePages(c.spec, c.total)
		if c.err {
			if err == nil {
				t.Errorf("parsePages(%q): expected error, got %v", c.spec, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("parsePages(%q): unexpected error: %v", c.spec, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("parsePages(%q) = %v, want %v", c.spec, got, c.want)
		}
	}
}

func TestParseImageMode(t *testing.T) {
	cases := map[string]folio.ImageMode{
		"":        folio.ImagesOff,
		"off":     folio.ImagesOff,
		"embed":   folio.ImagesEmbed,
		"sidecar": folio.ImagesSidecar,
	}
	for in, want := range cases {
		got, err := parseImageMode(in)
		if err != nil || got != want {
			t.Errorf("parseImageMode(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := parseImageMode("bogus"); err == nil {
		t.Fatal("expected an error for an unknown image mode")
	}
}

func TestParseTableMode(t *testing.T) {
	for in, want := range map[string]folio.TableMode{
		"": folio.TableGFM, "gfm": folio.TableGFM, "HTML": folio.TableHTML, "auto": folio.TableAuto,
	} {
		got, err := parseTableMode(in)
		if err != nil || got != want {
			t.Errorf("parseTableMode(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := parseTableMode("csv"); err == nil {
		t.Error("parseTableMode accepted an unknown mode")
	}
}

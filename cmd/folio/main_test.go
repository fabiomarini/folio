package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/fabiomarini/folio"
)

func TestCommandTree(t *testing.T) {
	root := newRootCmd()
	if root.Name() != "folio" {
		t.Fatalf("root command name = %q, want folio", root.Name())
	}

	md, _, err := root.Find([]string{"md"})
	if err != nil {
		t.Fatalf("find md: %v", err)
	}
	if md == root {
		t.Fatal("md is not registered as a subcommand")
	}

	wantRootFlags := []string{"output", "dpi", "format", "quality", "flat", "pages", "list", "detect"}
	for _, name := range wantRootFlags {
		if root.Flags().Lookup(name) == nil {
			t.Errorf("root command is missing --%s", name)
		}
	}
	if root.PersistentFlags().Lookup("lib") == nil {
		t.Error("root command is missing persistent --lib")
	}

	wantMDFlags := []string{"output", "stdout", "pages", "no-page-markers", "tables", "html-tables", "images", "image-dir"}
	for _, name := range wantMDFlags {
		if md.Flags().Lookup(name) == nil {
			t.Errorf("md command is missing --%s", name)
		}
	}

	epub, _, err := root.Find([]string{"epub"})
	if err != nil {
		t.Fatalf("find epub: %v", err)
	}
	if epub == root {
		t.Fatal("epub is not registered as a subcommand")
	}
	wantEPUBFlags := []string{
		"output", "pages", "tables", "html-tables", "title", "author",
		"language", "chapter-level", "cover-page", "no-images",
	}
	for _, name := range wantEPUBFlags {
		flag := epub.Flags().Lookup(name)
		if flag == nil {
			t.Errorf("epub command is missing --%s", name)
		}
	}
	if flag := epub.Flags().Lookup("cover-page"); flag != nil && flag.DefValue != "1" {
		t.Errorf("--cover-page default = %q, want 1", flag.DefValue)
	}
}

func TestRootHelpListsCommands(t *testing.T) {
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute --help: %v", err)
	}
	help := out.String()
	for _, want := range []string{"Available Commands:", "md", "epub", "--pages", "--output", "--dpi"} {
		if !strings.Contains(help, want) {
			t.Errorf("root help missing %q:\n%s", want, help)
		}
	}
}

func TestMarkdownHelp(t *testing.T) {
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"md", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute md --help: %v", err)
	}
	help := out.String()
	for _, want := range []string{"--tables", "--images", "--no-page-markers", "--lib"} {
		if !strings.Contains(help, want) {
			t.Errorf("md help missing %q:\n%s", want, help)
		}
	}
}

func TestEPUBHelp(t *testing.T) {
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"epub", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute epub --help: %v", err)
	}
	help := out.String()
	for _, want := range []string{"--chapter-level", "--cover-page", "--no-images", "--language", "--lib"} {
		if !strings.Contains(help, want) {
			t.Errorf("epub help missing %q:\n%s", want, help)
		}
	}
}

func TestRunExitCodes(t *testing.T) {
	if got := run([]string{"--bogus"}); got != 2 {
		t.Errorf("run(--bogus) = %d, want 2", got)
	}
	if got := run(nil); got != 2 {
		t.Errorf("run(nil) = %d, want 2", got)
	}
}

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

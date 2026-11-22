package app

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func testHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if os.PathSeparator == '\\' {
		t.Setenv("USERPROFILE", home)
	} else {
		t.Setenv("HOME", home)
	}
	return home
}
func TestBundleTildePathsUseHomeAndKeepNoOverwriteProtection(t *testing.T) {
	home := testHome(t)
	b := Bundle{Version: bundleVersion, Aliases: []BundleAlias{{Name: "home", Type: aliasTC, Value: "tc-example"}}}
	if err := writeBundle("~/exported.tailchase", b, "password"); err != nil {
		t.Fatal(err)
	}
	actual := filepath.Join(home, "exported.tailchase")
	before, err := os.ReadFile(actual)
	if err != nil {
		t.Fatal("export did not resolve home", err)
	}
	loaded, err := readBundle("~/exported.tailchase", "password")
	if err != nil || !reflect.DeepEqual(loaded, b) {
		t.Fatal("import did not resolve home", err)
	}
	if err := writeBundle("~/exported.tailchase", b, "password"); err == nil {
		t.Fatal("existing file overwritten")
	}
	after, err := os.ReadFile(actual)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("failed overwrite changed file", err)
	}
	if err := writeBundle("~/missing/exported.tailchase", b, "password"); err == nil {
		t.Fatal("missing parent directory silently created")
	}
}
func TestExpandHomePathPreservesOtherPaths(t *testing.T) {
	home := testHome(t)
	for input, want := range map[string]string{"~": home, "~/exports/file": filepath.Join(home, "exports", "file"), "relative.tailchase": "relative.tailchase", "~other/file": "~other/file", "": "", filepath.Join(home, "absolute.tailchase"): filepath.Join(home, "absolute.tailchase")} {
		got, err := expandHomePath(input)
		if err != nil || got != want {
			t.Fatal("unexpected path expansion", input, got, err)
		}
	}
	if os.PathSeparator == '\\' {
		got, err := expandHomePath(`~\file`)
		if err != nil || got != filepath.Join(home, "file") {
			t.Fatal(got, err)
		}
	}
}

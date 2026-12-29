package launch

import (
	"reflect"
	"strings"
	"testing"
)

func TestExpandPlaceholders(t *testing.T) {
	got, err := Expand([]string{"agent", "--repo", "{repository}", "--issue={issue}", "literal"}, map[string]string{
		"repository": "defilan/demo",
		"issue":      "12",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"agent", "--repo", "defilan/demo", "--issue=12", "literal"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestExpandUnknownPlaceholder(t *testing.T) {
	if _, err := Expand([]string{"{missing}"}, map[string]string{}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("error = %v", err)
	}
}

func TestExpandLeavesShellVariables(t *testing.T) {
	got, err := Expand([]string{"sh", "-c", "echo ${HOME-unset} {issue}"}, map[string]string{"issue": "3"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"sh", "-c", "echo ${HOME-unset} 3"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestFilterEnv(t *testing.T) {
	env := []string{"A=1", "B=2", "C=3=4"}
	got := FilterEnv(env, []string{"B", "C"})
	want := []string{"A=1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

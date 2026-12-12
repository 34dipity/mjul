package main

import (
	"reflect"
	"testing"
)

func TestParseCommandAcceptsEachCommand(t *testing.T) {
	cases := []struct {
		args []string
		want command
	}{
		{[]string{"check"}, command{kind: commandCheck}},
		{[]string{"format"}, command{kind: commandFormat}},
		{[]string{"generate"}, command{kind: commandGenerate}},
		{[]string{"staged"}, command{kind: commandStaged}},
		{[]string{"staged", "a.go", "docs/b.md"}, command{kind: commandStaged, paths: []string{"a.go", "docs/b.md"}}},
		{[]string{"commit-message", ".git/COMMIT_EDITMSG"}, command{kind: commandCommitMessage, paths: []string{".git/COMMIT_EDITMSG"}}},
	}
	for _, c := range cases {
		got, err := parseCommand(c.args)
		if err != nil {
			t.Errorf("parseCommand(%q) failed: %v", c.args, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("parseCommand(%q) = %+v, want %+v", c.args, got, c.want)
		}
	}
}

func TestParseCommandRefusesMalformedArguments(t *testing.T) {
	cases := [][]string{
		nil,
		{"lint"},
		{"check", "extra"},
		{"format", "extra"},
		{"generate", "extra"},
		{"commit-message"},
		{"commit-message", "a", "b"},
	}
	for _, args := range cases {
		if got, err := parseCommand(args); err == nil {
			t.Errorf("parseCommand(%q) = %+v, want a usage error", args, got)
		}
	}
}

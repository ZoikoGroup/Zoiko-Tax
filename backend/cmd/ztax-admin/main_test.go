package main

import (
	"strings"
	"testing"
)

func TestParseRefusesIncompleteCommands(t *testing.T) {
	for name, tc := range map[string]struct{ args, want string }{
		"nothing":          {"", "usage"},
		"unknown verb":     {"tenant delete", "unknown command"},
		"unknown staff":    {"staff close", "unknown command"},
		"no username":      {"staff add --operator jo --reason r", "--username is required"},
		"no reason":        {"tenant suspend --tenant acme --operator jo", "--reason is required"},
		"no operator":      {"tenant suspend --tenant acme --reason r", "--operator is required"},
		"no admin email":   {"tenant create --tenant acme --name A --operator jo --reason r", "--admin-email is required"},
		"unconfirmed":      {"tenant close --tenant acme --operator jo --reason r", "--confirm acme"},
		"wrong confirm":    {"tenant close --tenant acme --operator jo --reason r --confirm acne", "--confirm acme"},
		"password as flag": {"tenant create --password x", "not defined"},
		"stray argument":   {"tenant list acme", "unexpected argument"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parse(strings.Fields(tc.args)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

func TestParseAcceptsClose(t *testing.T) {
	c, err := parse(strings.Fields("tenant close --tenant acme --operator jo --reason r --confirm acme"))
	if err != nil {
		t.Fatal(err)
	}
	if c.verb != "close" || c.tenant != "acme" || c.by.Operator != "jo" || c.by.Reason != "r" {
		t.Fatalf("got %+v", c)
	}
}

func TestReadPassword(t *testing.T) {
	for in, want := range map[string]string{"pass word\r\nrest": "pass word", "no-newline": "no-newline"} {
		if got, err := readPassword(strings.NewReader(in)); err != nil || got != want {
			t.Fatalf("%q: got %q, %v", in, got, err)
		}
	}
	if _, err := readPassword(strings.NewReader("\n")); err == nil {
		t.Fatal("an empty password was accepted")
	}
}

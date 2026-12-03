package models

import (
	"errors"
	"strings"
	"testing"
)

func TestCleanChannelName(t *testing.T) {
	name, err := CleanChannelName("  Finance   team ")
	if err != nil || name != "Finance team" {
		t.Fatalf("got %q, %v", name, err)
	}
	var verr *ChannelValidationError
	if _, err := CleanChannelName("   "); !errors.As(err, &verr) {
		t.Fatalf("blank name: %v", err)
	}
	if _, err := CleanChannelName(strings.Repeat("é", ChannelNameLimit)); err != nil {
		t.Fatalf("limit counts characters, not bytes: %v", err)
	}
	if _, err := CleanChannelName(strings.Repeat("a", ChannelNameLimit+1)); !errors.As(err, &verr) {
		t.Fatalf("long name: %v", err)
	}
}

func TestJoinNames(t *testing.T) {
	cases := map[string][]string{"": nil, "a": {"a"}, "a and b": {"a", "b"}, "a, b and c": {"a", "b", "c"}}
	for want, in := range cases {
		if got := joinNames(in); got != want {
			t.Errorf("joinNames(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestChannelPreview(t *testing.T) {
	if channelPreview("", DirectMessageTypeImage) != "Photo" || channelPreview("", DirectMessageTypeVoice) != "Voice note" ||
		channelPreview("hi", DirectMessageTypeImage) != "hi" || channelPreview("x added y", ChannelMessageTypeSys) != "x added y" {
		t.Fatal("unexpected preview")
	}
}

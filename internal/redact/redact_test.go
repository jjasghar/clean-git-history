package redact

import (
	"bytes"
	"testing"
)

func TestApplyLine(t *testing.T) {
	p := Prepare([]string{"secret"}, ModeLine, "[REDACTED]")
	out, ch := p.Apply([]byte("a\nb secret c\nd"))
	if !ch {
		t.Fatal("expected change")
	}
	want := "a\n[REDACTED]\nd"
	if string(out) != want {
		t.Fatalf("got %q want %q", out, want)
	}
}

func TestApplySubstring(t *testing.T) {
	p := Prepare([]string{"xy", "abc"}, ModeSubstring, "X")
	out, ch := p.Apply([]byte("abcabc"))
	if !ch {
		t.Fatal("expected change")
	}
	// longer pattern "abc" first replaces with X
	if string(out) != "XX" {
		t.Fatalf("got %q", out)
	}
}

func TestLooksBinary(t *testing.T) {
	if !LooksBinary([]byte("hello\x00")) {
		t.Fatal("expected binary")
	}
	if LooksBinary([]byte("hello\n")) {
		t.Fatal("expected text")
	}
}

func TestLooksBinarySniffWindow(t *testing.T) {
	pad := bytes.Repeat([]byte("a"), 9000)
	b := append(pad, 0)
	if LooksBinary(b) {
		t.Fatal("NUL beyond sniff window is ignored by design")
	}
}

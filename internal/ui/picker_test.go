package ui

import (
	"strings"
	"testing"
)

func TestPickerSelectionAndCancellation(t *testing.T) {
	p := picker{choices: []Choice{
		{Title: "merge", ID: "a/b", Description: "\x1b[1m", Search: "merge 筛选"},
		{Title: "rg", ID: "c/d", Search: "rg", Commands: []string{"rg"}},
	}}
	p.filter()
	var screen strings.Builder
	p.draw(&screen, 80, 24)
	if strings.Contains(screen.String(), "\x1b[1m") {
		t.Fatal("control sequence reached terminal")
	}
	p.key("\x1b[B")
	p.key("\x1b[B")
	if p.cursor != 1 {
		t.Fatal(p.cursor)
	}
	p.key("筛")
	p.key("选")
	p.key("\x7f")
	if p.query != "筛" || len(p.hits) != 1 || p.cursor != 0 {
		t.Fatal(p)
	}
	p.key("x")
	p.key("\r")
	if p.detail {
		t.Fatal("opened empty selection")
	}
	p.key("\x15")
	p.key("r")
	p.key("g")
	if len(p.hits) != 2 || p.hits[0] != 1 {
		t.Fatal("exact command not first", p.hits)
	}
	p.key("\r")
	if !p.detail {
		t.Fatal("no detail")
	}
	if _, done := p.key("\r"); done || p.detail {
		t.Fatal("confirmed without explicit y")
	}
	p.key("\r")
	p.key("\x1b")
	p.key("\r")
	if sel, done := p.key("y"); !done || sel != 1 {
		t.Fatal(sel, done)
	}
	if sel, done := p.key("\x03"); !done || sel != -1 {
		t.Fatal(sel, done)
	}
}

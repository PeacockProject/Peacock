package oobe

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestActionMustMatchPhonePrompt(t *testing.T) {
	c := &Client{ctx: context.Background(), send: make(chan answer, 1), page: &Page{Revision: 4, Action: "next"}}
	for _, test := range []struct {
		rev    uint64
		action string
		values []string
	}{
		{3, "next", nil}, {4, "finish", nil}, {4, "back", nil}, {4, "internet", nil}, {4, "next", []string{"one\ntwo"}}, {4, "next", []string{"a\x00b"}},
	} {
		if err := c.Answer(test.rev, test.action, test.values); err == nil {
			t.Fatalf("accepted %+v", test)
		}
	}
	if err := c.Answer(4, "next", []string{"a"}); err != nil {
		t.Fatal(err)
	}
}

// Exercise the real wizard and shared catalog in an isolated simulator.
// Never send synthetic setup answers to a physical phone.
func TestSimulator(t *testing.T) {
	code := os.Getenv("OOBE_SIM_CODE")
	if code == "" {
		t.Skip("requires the LVGL simulator")
	}
	prefix, err := Fingerprint("127.0.0.1:4242")
	if err != nil || len(prefix) != 12 || !strings.HasPrefix(code, prefix+"-") {
		t.Fatal("incorrect phone identity", err)
	}
	if _, err := Connect("127.0.0.1:4242", "000000000000-000000"); err == nil {
		t.Fatal("accepted wrong fingerprint")
	}
	c, err := Connect("127.0.0.1:4242", code)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	wait := func(ready func(*Page) bool) *Page {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		var last *Page
		for time.Now().Before(deadline) {
			p, err := c.Page()
			if err != nil {
				t.Fatal(err)
			}
			if p != nil {
				last = p
				b, _ := json.Marshal(p)
				if strings.Contains(string(b), "TestSecret") {
					t.Fatal("password in page")
				}
				if ready(p) {
					t.Log(p.Title, p.Action, p.Error)
					return p
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timeout: %+v", last)
		return nil
	}
	var rev uint64
	next := func(values ...string) *Page {
		t.Helper()
		p := wait(func(p *Page) bool { return p.Revision > rev && p.Action != "" })
		rev = p.Revision
		if err := c.Answer(rev, p.Action, values); err != nil {
			t.Fatal(err)
		}
		return p
	}
	next()
	if os.Getenv("OOBE_SIM_ONLINE") != "" {
		p := wait(func(p *Page) bool { return p.Internet })
		if err := c.Answer(p.Revision, "internet", nil); err != nil {
			t.Fatal(err)
		}
		failed := wait(func(p *Page) bool { return p.Forwarding && p.Action == "retry" })
		if err := c.Answer(failed.Revision, "retry", nil); err != nil {
			t.Fatal(err)
		}
		wait(func(p *Page) bool { return p.Forwarding && p.Action == "next" })
	}
	next()
	next("123bad", "TestSecret")
	p := wait(func(p *Page) bool { return p.Error != "" })
	if len(p.Fields) != 2 || p.Fields[1].Type != "password" {
		t.Fatal("missing password field")
	}
	if err := c.Answer(rev, p.Action, []string{"ember", "TestSecret"}); err != nil {
		t.Fatal(err)
	}
	// Drop a control connection and re-pair mid-form. No setup state
	// should be lost, and sharing must require fresh consent.
	wait(func(p *Page) bool { return p.Revision > rev })
	c.Close()
	time.Sleep(500 * time.Millisecond)
	c, err = Connect("127.0.0.1:4242", code)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	resume := wait(func(p *Page) bool { return p.Revision > rev && !p.Forwarding })
	if resume.Internet {
		if err := c.Answer(resume.Revision, "internet", nil); err != nil {
			t.Fatal(err)
		}
		wait(func(p *Page) bool { return p.Forwarding })
	}
	next("test-device")
	next("UTC")
	next("en_US.UTF-8")
	p = wait(func(p *Page) bool { return p.Revision > rev })
	vals := []string{"XFCE"}
	if len(p.Fields) == 2 {
		vals = append(vals, "none")
	}
	next(vals...)
	p = wait(func(p *Page) bool { return p.Revision > rev })
	if len(p.Fields) == 2 {
		next("XFCE", "none")
	}
	p = next()
	if len(p.Fields) < 5 || p.Fields[0].Type != "info" {
		t.Fatalf("expected review, got %+v", p)
	}
	p = next()
	if p.Action != "finish" {
		t.Fatalf("expected finish, got %q", p.Action)
	}
	time.Sleep(400 * time.Millisecond)
}

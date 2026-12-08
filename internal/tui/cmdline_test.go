package tui

import "testing"

var cmdlineViews = []ViewName{
	{Name: "vm", Desc: "virtual machines"},
	{Name: "containers", Aliases: []string{"docker", "ctr"}, Desc: "Docker containers"},
	{Name: "images", Desc: "Docker images"},
	{Name: "pods", Aliases: []string{"k8s"}, Desc: "Kubernetes pods"},
	{Name: "deployments", Aliases: []string{"deploy"}, Desc: "Kubernetes deployments"},
	{Name: "services", Aliases: []string{"svc"}, Desc: "Kubernetes services"},
}

func TestCmdlineResolve(t *testing.T) {
	tests := []struct {
		name, input, canonical, filter string
		builtin                        BuiltinKind
		wantErr                        string
	}{
		{"exact", "pods", "pods", "", BuiltinNone, ""},
		{"alias", "DOCKER", "containers", "", BuiltinNone, ""},
		{"prefix", "dep", "deployments", "", BuiltinNone, ""},
		{"filter", "pods kube system", "pods", "kube system", BuiltinNone, ""},
		{"quit", "QUIT", "", "", BuiltinQuit, ""},
		{"help", "h", "", "", BuiltinHelp, ""},
		{"empty", " \t", "", "", BuiltinNone, "empty view name"},
		{"ambiguous", "d", "", "", BuiltinNone, `ambiguous view "d": containers, deployments`},
		{"unknown hint", "poo", "", "", BuiltinNone, `unknown view "poo"; did you mean pods?`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolve(tt.input, cmdlineViews)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Canonical != tt.canonical || got.Filter != tt.filter || got.Builtin != tt.builtin {
				t.Fatalf("result = %#v", got)
			}
		})
	}
}

func TestCmdlineCandidates(t *testing.T) {
	got := candidates("d", cmdlineViews)
	if len(got) != 3 || got[0].Text != "deployments" || got[1].Text != "docker → containers" || got[2].Text != "deploy → deployments" {
		t.Fatalf("candidates = %#v", got)
	}
	if got = candidates("pods ", cmdlineViews); got != nil {
		t.Fatalf("filter candidates = %#v", got)
	}
}

func TestCmdlineCompletion(t *testing.T) {
	var c completer
	if got, index := c.complete("d", cmdlineViews, false); got != "d" || index != -1 {
		t.Fatalf("first tab = %q, %d", got, index)
	}
	if got, index := c.complete("d", cmdlineViews, false); got != "deployments" || index != 0 {
		t.Fatalf("second tab = %q, %d", got, index)
	}
	if got, index := c.complete("deployments", cmdlineViews, false); got != "docker" || index != 1 {
		t.Fatalf("cycle tab = %q, %d", got, index)
	}
	if got, index := c.complete("docker", cmdlineViews, true); got != "deployments" || index != 0 {
		t.Fatalf("reverse tab = %q, %d", got, index)
	}
	c.reset()
	if got, index := c.complete("s", cmdlineViews, false); got != "s" || index != -1 {
		t.Fatalf("reset tab = %q, %d", got, index)
	}
}

func TestCmdlineHistory(t *testing.T) {
	var h history
	h.add("one")
	h.add("one")
	for i := 2; i <= 55; i++ {
		h.add(string(rune('a' + i%26)))
	}
	if len(h.entries) != 50 {
		t.Fatalf("history length = %d", len(h.entries))
	}
	if got := h.up("draft"); got == "draft" {
		t.Fatal("up did not enter history")
	}
	for i := 0; i < 60; i++ {
		h.up("")
	}
	for i := 0; i < 60; i++ {
		h.down()
	}
	if got := h.down(); got != "draft" {
		t.Fatalf("draft = %q", got)
	}
}

func TestCommandLineKeepsDraftAcrossHistory(t *testing.T) {
	p := commandLine{input: "vm list"}
	p.addHistory()
	p.setInput("draft")
	p.previous()
	if p.input != "vm list" {
		t.Fatalf("previous = %q", p.input)
	}
	p.next()
	if p.input != "draft" {
		t.Fatalf("draft = %q", p.input)
	}
}

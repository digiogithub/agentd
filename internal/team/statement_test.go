package team

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

var h64 = strings.Repeat("ab", 32)

func sampleAsk() AskStatement {
	return AskStatement{Team: "acme", Ask: "a17", From: "ana/claude@api", To: "area:db",
		Question: "May I add an index on users(email)?\nIt locks for ~2s.", Options: []string{"yes", "no"},
		Task: "t3", Created: "2026-12-02T10:00:00Z"}
}

func TestStatementBytesExact(t *testing.T) {
	ask := sampleAsk()
	got, err := ask.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	want := "agentd-team/1 ask\nteam=acme\nask=a17\nfrom=ana/claude@api\nto=area:db\nquestion=" +
		TextHash(ask.Question) + "\noptions=" + TextHash("yes\nno") + "\ntask=t3\ncreated=2026-12-02T10:00:00Z\n"
	if string(got) != want {
		t.Fatalf("ask bytes:\n%s\nwant:\n%s", got, want)
	}
	ask.Task, ask.Options = "", nil
	got, _ = ask.Bytes()
	if !strings.Contains(string(got), "\noptions="+TextHash("")+"\ntask=\n") {
		t.Fatalf("empty optional values: %s", got)
	}
	fr := ForceReleaseStatement{Team: "acme", Resource: "staging-db", Lease: "l9", By: "ana", At: "2026-12-02T10:00:00Z"}
	got, _ = fr.Bytes()
	if string(got) != "agentd-team/1 force_release\nteam=acme\nresource=staging-db\nlease=l9\nby=ana\nat=2026-12-02T10:00:00Z\n" {
		t.Fatalf("force_release bytes: %q", got)
	}
	r := RosterStatement{Team: "acme", Version: 1, Prev: "-", Body: h64, IssuedAt: "2026-12-02T10:00:00Z"}
	got, _ = r.Bytes()
	if string(got) != "agentd-team/1 roster\nteam=acme\nversion=1\nprev=-\nbody="+h64+"\nissued_at=2026-12-02T10:00:00Z\n" {
		t.Fatalf("roster bytes: %q", got)
	}
}

func TestStatementValidation(t *testing.T) {
	okReview := ReviewStatement{Team: "acme", Ask: "a1", QHash: h64, Reviewer: "beto", Decision: DecisionApprove,
		Text: TextHash(""), At: "2026-12-02T10:00:00Z", Expires: "2026-12-03T10:00:00Z"}
	okConfirm := ConfirmStatement{Team: "acme", Ask: "a1", QHash: h64, Owner: "ana", Review: h64,
		Decision: DecisionConfirm, Text: TextHash(""), At: "2026-12-02T10:00:00Z"}
	okRoster := RosterStatement{Team: "acme", Version: 2, Prev: h64, Body: h64, IssuedAt: "2026-12-02T10:00:00Z"}
	cases := []struct {
		name string
		st   Statement
		ok   bool
	}{
		{"review ok", okReview, true},
		{"review changes", func() Statement { s := okReview; s.Decision = DecisionChanges; return s }(), true},
		{"review bad decision", func() Statement { s := okReview; s.Decision = "confirm"; return s }(), false},
		{"review newline", func() Statement { s := okReview; s.Ask = "a\n1"; return s }(), false},
		{"review cr", func() Statement { s := okReview; s.Ask = "a\r1"; return s }(), false},
		{"review nul", func() Statement { s := okReview; s.Ask = "a\x001"; return s }(), false},
		{"review text not hash", func() Statement { s := okReview; s.Text = "hello"; return s }(), false},
		{"review expires before at", func() Statement { s := okReview; s.Expires = s.At; return s }(), false},
		{"review fractional", func() Statement { s := okReview; s.At = "2026-12-02T10:00:00.5Z"; return s }(), false},
		{"review offset", func() Statement { s := okReview; s.At = "2026-12-02T11:00:00+01:00"; return s }(), false},
		{"review lowercase z", func() Statement { s := okReview; s.At = "2026-12-02t10:00:00z"; return s }(), false},
		{"review bad user", func() Statement { s := okReview; s.Reviewer = "Beto"; return s }(), false},
		{"confirm ok", okConfirm, true},
		{"confirm reject", func() Statement { s := okConfirm; s.Decision = DecisionReject; return s }(), true},
		{"confirm approve", func() Statement { s := okConfirm; s.Decision = DecisionApprove; return s }(), false},
		{"confirm empty review", func() Statement { s := okConfirm; s.Review = ""; return s }(), false},
		{"roster ok", okRoster, true},
		{"roster genesis prev hash", RosterStatement{Team: "acme", Version: 1, Prev: h64, Body: h64, IssuedAt: "2026-12-02T10:00:00Z"}, false},
		{"roster v2 prev dash", func() Statement { s := okRoster; s.Prev = "-"; return s }(), false},
		{"roster v0", func() Statement { s := okRoster; s.Version = 0; return s }(), false},
		{"roster upper hex", func() Statement { s := okRoster; s.Body = strings.ToUpper(h64); return s }(), false},
		{"roster bad team", func() Statement { s := okRoster; s.Team = "Acme"; return s }(), false},
		{"ask option newline", func() Statement { s := sampleAsk(); s.Options = []string{"a\nb"}; return s }(), false},
		{"ask empty question", func() Statement { s := sampleAsk(); s.Question = ""; return s }(), false},
		{"ask task newline", func() Statement { s := sampleAsk(); s.Task = "t\n"; return s }(), false},
		{"force bad resource", ForceReleaseStatement{Team: "acme", Resource: "DB", Lease: "l", By: "ana", At: "2026-12-02T10:00:00Z"}, false},
	}
	for _, c := range cases {
		_, err := c.st.Bytes()
		if c.ok != (err == nil) {
			t.Errorf("%s: err = %v", c.name, err)
		}
		if err != nil && !errors.Is(err, ErrBadStatement) {
			t.Errorf("%s: error not ErrBadStatement: %v", c.name, err)
		}
	}
}

func TestSignedStatementVerify(t *testing.T) {
	f := newFixture(t)
	body := f.body(t, 1, true)
	resolve := body.Resolver()
	qh, err := sampleAsk().QHash()
	if err != nil {
		t.Fatal(err)
	}
	rv := ReviewStatement{Team: "acme", Ask: "a17", QHash: qh, Reviewer: "beto", Decision: DecisionApprove,
		Text: TextHash("ok, at night"), At: "2026-12-02T10:05:00Z", Expires: "2026-12-03T10:00:00Z"}
	sig, err := SignStatement(f.beto, rv)
	if err != nil {
		t.Fatal(err)
	}
	signed := SignedReview{ReviewStatement: rv, Signature: sig}
	if err := signed.Verify(resolve); err != nil {
		t.Fatal(err)
	}
	// JSON round trip keeps everything flat and verifiable.
	raw, _ := json.Marshal(signed)
	if !strings.Contains(string(raw), `"kid":"`) || !strings.Contains(string(raw), `"reviewer":"beto"`) {
		t.Fatalf("json: %s", raw)
	}
	var back SignedReview
	if err := json.Unmarshal(raw, &back); err != nil || back.Verify(resolve) != nil {
		t.Fatalf("round trip: %v", err)
	}

	tamper := signed
	tamper.Decision = DecisionReject
	if err := tamper.Verify(resolve); !errors.Is(err, ErrBadSignature) {
		t.Errorf("modified decision: %v", err)
	}
	tamper = signed
	tamper.Text = TextHash("other")
	if err := tamper.Verify(resolve); !errors.Is(err, ErrBadSignature) {
		t.Errorf("modified text: %v", err)
	}
	// Signed by eve (not in the roster).
	eveSig, _ := SignStatement(f.eve, rv)
	if err := (SignedReview{rv, eveSig}).Verify(resolve); !errors.Is(err, ErrUnknownKID) {
		t.Errorf("unknown signer: %v", err)
	}
	// Eve's signature presented under beto's kid.
	if err := (SignedReview{rv, Signature{KID: sig.KID, Sig: eveSig.Sig}}).Verify(resolve); !errors.Is(err, ErrBadSignature) {
		t.Errorf("wrong signer: %v", err)
	}
	// A resolver returning a key whose id is not the kid.
	lying := func(string) ([]byte, error) { return spkiOf(t, f.eve), nil }
	if err := signed.Verify(lying); !errors.Is(err, ErrBadKey) {
		t.Errorf("kid mismatch: %v", err)
	}
	if err := (SignedReview{rv, Signature{KID: sig.KID, Sig: "!!"}}).Verify(resolve); !errors.Is(err, ErrBadSignature) {
		t.Errorf("bad b64: %v", err)
	}
	if err := (SignedReview{rv, Signature{KID: "nope", Sig: sig.Sig}}).Verify(resolve); !errors.Is(err, ErrUnknownKID) {
		t.Errorf("bad kid: %v", err)
	}

	cf := ConfirmStatement{Team: "acme", Ask: "a17", QHash: qh, Owner: "ana", Decision: DecisionConfirm,
		Text: TextHash(""), At: "2026-12-02T10:06:00Z"}
	cf.Review, _ = StatementHash(rv)
	csig, _ := SignStatement(f.ana, cf)
	if err := (SignedConfirm{cf, csig}).Verify(resolve); err != nil {
		t.Errorf("confirm: %v", err)
	}
	fr := ForceReleaseStatement{Team: "acme", Resource: "staging-db", Lease: "l1", By: "ana", At: "2026-12-02T10:00:00Z"}
	fsig, _ := SignStatement(f.ana, fr)
	if err := (SignedForceRelease{fr, fsig}).Verify(resolve); err != nil {
		t.Errorf("force_release: %v", err)
	}
	fr.By = "beto"
	if err := (SignedForceRelease{fr, fsig}).Verify(resolve); !errors.Is(err, ErrBadSignature) {
		t.Errorf("force_release tampered: %v", err)
	}
}

func TestQHashBindsQuestion(t *testing.T) {
	a := sampleAsk()
	h1, _ := a.QHash()
	for _, mut := range []func(*AskStatement){
		func(s *AskStatement) { s.Question += "!" },
		func(s *AskStatement) { s.Options = []string{"yes"} },
		func(s *AskStatement) { s.Options = []string{"yes\x20", "no"} },
		func(s *AskStatement) { s.Task = "" },
		func(s *AskStatement) { s.To = "@beto" },
	} {
		b := sampleAsk()
		mut(&b)
		if h2, err := b.QHash(); err != nil || h2 == h1 {
			t.Errorf("qhash unchanged or err %v", err)
		}
	}
}

func TestConfirmPreReview(t *testing.T) {
	c := ConfirmStatement{Team: "acme", Ask: "a1", QHash: HashHex([]byte("q")), Owner: "ana",
		Review: PreReview, Decision: DecisionConfirm, Text: TextHash(""), At: "2026-12-02T10:00:00Z"}
	b, err := c.Bytes()
	if err != nil {
		t.Fatalf("pre confirm: %v", err)
	}
	if !c.IsPre() || !strings.Contains(string(b), "\nreview=-\n") {
		t.Fatalf("pre confirm bytes: %q", b)
	}
	c.Review = "x"
	if _, err := c.Bytes(); err == nil {
		t.Fatal("bad review accepted")
	}
}

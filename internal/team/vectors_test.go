package team

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Vector file for the Dart client (agentd-app). Self-describing: every entry
// carries its inputs, the exact statement bytes, the statement hash and a
// signature that verifies. Signatures here are RFC 6979 deterministic so the
// file is stable; real signers are randomized and verifiers must not expect
// a given signature value.

type vecKey struct {
	Name      string `json:"name"`
	ScalarHex string `json:"private_scalar_hex"` // TEST ONLY
	SPKI      string `json:"spki_der_b64url"`
	KID       string `json:"kid"`
}

type vecStatement struct {
	Name     string          `json:"name"`
	Type     string          `json:"type"`
	Fields   json.RawMessage `json:"fields"`
	Bytes    string          `json:"statement"`
	BytesHex string          `json:"statement_hex"`
	Hash     string          `json:"statement_sha256"`
	Signer   string          `json:"signer,omitempty"`
	Wire     json.RawMessage `json:"wire,omitempty"` // fields + kid + sig, as on the wire
	QHash    string          `json:"qhash,omitempty"`
}

type vecInvalid struct {
	Name   string          `json:"name"`
	Type   string          `json:"type"`
	Wire   json.RawMessage `json:"wire"`
	Reason string          `json:"reason"`
}

type vecRoster struct {
	Version   uint64          `json:"version"`
	Body      string          `json:"body"` // the exact body bytes as a string
	BodyB64   string          `json:"body_b64url"`
	BodyHash  string          `json:"body_sha256"`
	Statement string          `json:"statement"`
	Hash      string          `json:"statement_sha256"`
	Signer    string          `json:"signer"`
	Wire      json.RawMessage `json:"wire"`
}

type vecChain struct {
	Description string      `json:"description"`
	Team        string      `json:"team"`
	GenesisHash string      `json:"genesis_hash"`
	Versions    []vecRoster `json:"versions"`
	Rejected    []vecRoster `json:"rejected"`
}

type vecFile struct {
	Description string         `json:"description"`
	Algorithm   string         `json:"algorithm"`
	KIDRule     string         `json:"kid_rule"`
	TimeLayout  string         `json:"time_layout"`
	Keys        []vecKey       `json:"keys"`
	Statements  []vecStatement `json:"statements"`
	Invalid     []vecInvalid   `json:"invalid_signatures"`
	Chain       vecChain       `json:"roster_chain"`
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func buildVectors(t *testing.T) vecFile {
	f := newFixture(t)
	vf := vecFile{
		Description: "agentd team statements (docs/design/team-channels.md §4-§6). statement = bytes to sign/hash " +
			"(UTF-8, every line ends with \\n); every hash is over the statement bytes only, never the wire object. " +
			"Signatures are RFC 6979 deterministic here; real signatures are randomized.",
		Algorithm:  "ES256: ECDSA P-256 over SHA-256(statement), ASN.1 DER signature, base64url without padding",
		KIDRule:    "kid = \"k\" + lowercase base32 (RFC 4648, no padding) of SHA-256(SPKI DER), first 16 characters",
		TimeLayout: TimeLayout,
	}
	for _, name := range []string{"ana-desktop", "beto-phone"} {
		k := testKey(t, name)
		d, _ := k.Bytes()
		spki := spkiOf(t, k)
		vf.Keys = append(vf.Keys, vecKey{Name: name, ScalarHex: hex.EncodeToString(d), SPKI: EncodeB64(spki), KID: KeyID(spki)})
	}

	add := func(name string, st Statement, signer string, wire any) vecStatement {
		b, err := st.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		v := vecStatement{Name: name, Type: st.Type(), Fields: mustJSON(t, st), Bytes: string(b),
			BytesHex: hex.EncodeToString(b), Hash: HashHex(b), Signer: signer}
		if wire != nil {
			v.Wire = mustJSON(t, wire)
		}
		vf.Statements = append(vf.Statements, v)
		return v
	}

	ask := sampleAsk()
	qh, _ := ask.QHash()
	add("ask with options and task", ask, "", nil)
	vf.Statements[len(vf.Statements)-1].QHash = qh
	bare := AskStatement{Team: "acme", Ask: "a18", From: "ana/codex@web", To: "@beto", Question: "¿Puedo borrar la caché?",
		Created: "2026-12-02T10:01:00Z"}
	bqh, _ := bare.QHash()
	add("ask without options or task (empty values)", bare, "", nil)
	vf.Statements[len(vf.Statements)-1].QHash = bqh

	rv := ReviewStatement{Team: "acme", Ask: ask.Ask, QHash: qh, Reviewer: "beto", Decision: DecisionApprove,
		Text: TextHash("OK, run it after 22:00"), At: "2026-12-02T10:05:00Z", Expires: "2026-12-03T10:00:00Z"}
	rsig := signDet(t, f.beto, rv)
	add("review approve (text = sha256 of \"OK, run it after 22:00\")", rv, "beto-phone", SignedReview{rv, rsig})
	rvEmpty := rv
	rvEmpty.Decision, rvEmpty.Text = DecisionChanges, TextHash("")
	add("review changes with empty text", rvEmpty, "beto-phone", SignedReview{rvEmpty, signDet(t, f.beto, rvEmpty)})

	rh, _ := StatementHash(rv)
	cf := ConfirmStatement{Team: "acme", Ask: ask.Ask, QHash: qh, Owner: "ana", Review: rh, Decision: DecisionConfirm,
		Text: TextHash(""), At: "2026-12-02T10:06:00Z"}
	csig := signDet(t, f.ana, cf)
	add("confirm of the approve review, no owner text", cf, "ana-desktop", SignedConfirm{cf, csig})
	cfr := cf
	cfr.Decision, cfr.Text = DecisionReject, TextHash("Not today")
	add("confirm reject with owner text \"Not today\"", cfr, "ana-desktop", SignedConfirm{cfr, signDet(t, f.ana, cfr)})

	fr := ForceReleaseStatement{Team: "acme", Resource: "staging-db", Lease: "l42", By: "ana", At: "2026-12-02T11:00:00Z"}
	add("force_release", fr, "ana-desktop", SignedForceRelease{fr, signDet(t, f.ana, fr)})

	// Invalid signatures: verifiers must refuse each.
	tampered := SignedReview{rv, rsig}
	tampered.Decision = DecisionReject
	vf.Invalid = append(vf.Invalid,
		vecInvalid{"review with decision changed after signing", TypeReview, mustJSON(t, tampered), "bad_signature"},
		vecInvalid{"review signed by beto presented with ana's kid", TypeReview,
			mustJSON(t, SignedReview{rv, Signature{KID: csig.KID, Sig: rsig.Sig}}), "bad_signature"},
		vecInvalid{"confirm with time not in the layout", TypeConfirm,
			mustJSON(t, SignedConfirm{func() ConfirmStatement { c := cf; c.At = "2026-12-02T10:06:00.000Z"; return c }(), csig}), "bad_statement"},
	)

	// Roster chain: genesis (ana alone) then version 2 adding beto.
	rec := func(st SignedRoster, raw []byte, signer string) vecRoster {
		b, _ := st.Bytes()
		return vecRoster{Version: st.Version, Body: string(raw), BodyB64: EncodeB64(raw), BodyHash: HashHex(raw),
			Statement: string(b), Hash: HashHex(b), Signer: signer, Wire: mustJSON(t, st)}
	}
	raw1 := marshalBody(t, f.body(t, 1, false))
	st1 := signedRoster(t, f.ana, raw1, 1, GenesisPrev)
	g, _ := StatementHash(st1.RosterStatement)
	raw2 := marshalBody(t, f.body(t, 2, true))
	st2 := signedRoster(t, f.ana, raw2, 2, g)
	h2, _ := StatementHash(st2.RosterStatement)
	raw3 := marshalBody(t, f.body(t, 3, true))
	st3 := signedRoster(t, f.beto, raw3, 3, h2)
	vf.Chain = vecChain{
		Description: "versions must be accepted in order starting at genesis_hash; each rejected entry must be refused " +
			"after versions[] are accepted (version 3 signed by beto, whose device is not admin in version 2)",
		Team: "acme", GenesisHash: g,
		Versions: []vecRoster{rec(st1, raw1, "ana-desktop"), rec(st2, raw2, "ana-desktop")},
		Rejected: []vecRoster{rec(st3, raw3, "beto-phone")},
	}
	return vf
}

// TestVectors checks (and with AGENTD_WRITE_VECTORS=1 rewrites) the statement
// vectors the Dart client is tested against.
func TestVectors(t *testing.T) {
	vf := buildVectors(t)
	got, err := json.MarshalIndent(vf, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "statements.json")
	if os.Getenv("AGENTD_WRITE_VECTORS") == "1" {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with AGENTD_WRITE_VECTORS=1)", err)
	}
	if !bytes.Equal(want, got) {
		t.Fatal("vectors changed; the Dart client must be re-checked (AGENTD_WRITE_VECTORS=1 rewrites them)")
	}
	checkVectorFile(t, want)
}

// checkVectorFile consumes the file the way a client would: rebuild the bytes
// from the fields, compare, verify signatures, walk the chain.
func checkVectorFile(t *testing.T, raw []byte) {
	var vf vecFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatal(err)
	}
	pubs := map[string][]byte{}
	for _, k := range vf.Keys {
		spki, err := DecodeB64(k.SPKI)
		if err != nil || KeyID(spki) != k.KID {
			t.Fatalf("key %s: kid", k.Name)
		}
		pubs[k.KID] = spki
	}
	resolve := func(kid string) ([]byte, error) {
		if p, ok := pubs[kid]; ok {
			return p, nil
		}
		return nil, ErrUnknownKID
	}
	decode := func(typ string, b json.RawMessage) (Statement, Signature) {
		var sig Signature
		_ = json.Unmarshal(b, &sig)
		var st Statement
		var err error
		switch typ {
		case TypeAsk:
			var s AskStatement
			err, st = json.Unmarshal(b, &s), s
		case TypeReview:
			var s ReviewStatement
			err, st = json.Unmarshal(b, &s), s
		case TypeConfirm:
			var s ConfirmStatement
			err, st = json.Unmarshal(b, &s), s
		case TypeForceRelease:
			var s ForceReleaseStatement
			err, st = json.Unmarshal(b, &s), s
		case TypeRoster:
			var s RosterStatement
			err, st = json.Unmarshal(b, &s), s
		}
		if err != nil || st == nil {
			t.Fatalf("decode %s: %v", typ, err)
		}
		return st, sig
	}
	for _, v := range vf.Statements {
		st, _ := decode(v.Type, v.Fields)
		b, err := st.Bytes()
		if err != nil || string(b) != v.Bytes || hex.EncodeToString(b) != v.BytesHex || HashHex(b) != v.Hash {
			t.Errorf("%s: bytes differ (%v)", v.Name, err)
		}
		if v.QHash != "" && v.QHash != v.Hash {
			t.Errorf("%s: qhash", v.Name)
		}
		if v.Wire != nil {
			ws, sig := decode(v.Type, v.Wire)
			if err := VerifyStatement(ws, sig, resolve); err != nil {
				t.Errorf("%s: %v", v.Name, err)
			}
		}
	}
	for _, v := range vf.Invalid {
		st, sig := decode(v.Type, v.Wire)
		if err := VerifyStatement(st, sig, resolve); err == nil {
			t.Errorf("%s: verified", v.Name)
		}
	}
	var c *Chain
	for _, v := range vf.Chain.Versions {
		var st SignedRoster
		if err := json.Unmarshal(v.Wire, &st); err != nil {
			t.Fatal(err)
		}
		body, _ := DecodeB64(v.BodyB64)
		if string(body) != v.Body || HashHex(body) != v.BodyHash {
			t.Fatalf("v%d body", v.Version)
		}
		var err error
		if c == nil {
			c, err = VerifyGenesis(st, body, vf.Chain.GenesisHash)
		} else {
			err = c.Accept(st, body)
		}
		if err != nil || c.Head().Hash() != v.Hash {
			t.Fatalf("v%d: %v", v.Version, err)
		}
	}
	for _, v := range vf.Chain.Rejected {
		var st SignedRoster
		_ = json.Unmarshal(v.Wire, &st)
		body, _ := DecodeB64(v.BodyB64)
		if err := c.Accept(st, body); err == nil {
			t.Errorf("rejected v%d accepted", v.Version)
		}
	}
}

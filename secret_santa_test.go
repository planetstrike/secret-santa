package main

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"mime"
	"net/mail"
	"net/smtp"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mimeDecoder = mime.WordDecoder

func testRNG(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)) }

func person(id, actor string) Person {
	return Person{Id: id, ActorId: actor, FirstName: id, LastName: "x", PublicName: id, Email: id + "@example.com"}
}

func house(street, city string, people ...Person) Address {
	return Address{Address: street, City: city, State: "AZ", Zipcode: "85000", Residents: people}
}

func familyData() []Address {
	return []Address{
		house("1 A St", "Mesa", person("a1", "a2"), person("a2", "")),
		house("2 B St", "Mesa", person("b1", ""), person("b2", "b1"), person("b3", "")),
		house("3 C St", "Tempe", person("c1", ""), person("c2", "")),
	}
}

// checkDraw asserts every structural guarantee of a draw.
func checkDraw(t *testing.T, addresses []Address, rules RulesConfig, as []SecretSantaAssignment) {
	t.Helper()
	byID := createResidentMap(addresses)
	if len(as) != len(byID) {
		t.Fatalf("got %d assignments for %d people", len(as), len(byID))
	}
	gives, gets := map[string]bool{}, map[string]bool{}
	for _, a := range as {
		f, to := a.From.Person, a.To.Person
		if gives[f.Id] || gets[to.Id] {
			t.Fatalf("%s gives or %s receives more than once", f.Id, to.Id)
		}
		gives[f.Id], gets[to.Id] = true, true
		if f.Id == to.Id {
			t.Fatalf("%s drew themselves", f.Id)
		}
		if a.Actor.Person.Id == to.Id {
			t.Fatalf("%s's email goes to %s, who is also the recipient", f.Id, to.Id)
		}
		if normalizeEmail(a.Actor.Person.Email) == normalizeEmail(to.Email) {
			t.Fatalf("%s's email lands in recipient %s's inbox", f.Id, to.Id)
		}
		if f.ActorId != "" && a.Actor.Person.Id != f.ActorId {
			t.Fatalf("%s's email should go to actor %s, went to %s", f.Id, f.ActorId, a.Actor.Person.Id)
		}
		if f.ActorId == "" && a.Actor.Person.Id != f.Id {
			t.Fatalf("%s has no actor but email went to %s", f.Id, a.Actor.Person.Id)
		}
		if !rules.AllowSameResidenceExchange && householdKey(a.From.Address) == householdKey(a.To.Address) {
			t.Fatalf("%s and %s share a household", f.Id, to.Id)
		}
	}
}

func TestDrawInvariants(t *testing.T) {
	for _, allow := range []bool{false, true} {
		rules := RulesConfig{AllowSameResidenceExchange: allow}
		for seed := uint64(0); seed < 2000; seed++ {
			as, err := generateSecretSantaAssignments(familyData(), rules, testRNG(seed))
			if err != nil {
				t.Fatalf("allow=%v seed=%d: %v", allow, seed, err)
			}
			checkDraw(t, familyData(), rules, as)
		}
	}
}

func TestActorNeverDrawsOwnGiver(t *testing.T) {
	// Same-household pairs allowed: the case where the old code let an actor
	// receive the email naming themselves as the recipient.
	data := []Address{
		house("1 A St", "Mesa", person("jon", "liz"), person("liz", "")),
		house("2 B St", "Mesa", person("bob", ""), person("cat", "")),
	}
	rules := RulesConfig{AllowSameResidenceExchange: true}
	for seed := uint64(0); seed < 5000; seed++ {
		as, err := generateSecretSantaAssignments(data, rules, testRNG(seed))
		if err != nil {
			t.Fatal(err)
		}
		checkDraw(t, data, rules, as)
	}
}

func TestDrawCoversAllValidOutcomes(t *testing.T) {
	data := []Address{house("1 A St", "Mesa", person("a", ""), person("b", ""), person("c", ""), person("d", ""))}
	rules := RulesConfig{AllowSameResidenceExchange: true}
	seen := map[string]int{}
	rng := testRNG(42)
	for i := 0; i < 20000; i++ {
		as, err := generateSecretSantaAssignments(data, rules, rng)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, a := range as {
			m[a.From.Person.Id] = a.To.Person.Id
		}
		seen[m["a"]+m["b"]+m["c"]+m["d"]]++
	}
	if len(seen) != 9 {
		t.Fatalf("expected all 9 derangements of 4 people, saw %d: %v", len(seen), seen)
	}
	for k, n := range seen {
		if n < 1500 || n > 3000 {
			t.Errorf("outcome %s drawn %d times out of 20000, expected about 2222", k, n)
		}
	}
}

func TestHouseholdKey(t *testing.T) {
	a := Address{Address: "45 Beech Ave.", City: "Atlanta", State: "GA", Zipcode: "30303"}
	b := Address{Address: "  45  beech ave", City: "atlanta", State: "ga", Zipcode: "30303"}
	if householdKey(a) != householdKey(b) {
		t.Errorf("formatting differences should match: %q vs %q", householdKey(a), householdKey(b))
	}
	c := a
	c.City = "Tulsa"
	if householdKey(a) == householdKey(c) {
		t.Error("same street in different cities should be different households")
	}
}

func TestSameStreetDifferentCityCanPair(t *testing.T) {
	data := []Address{
		house("1 Main St", "Mesa", person("a", "")),
		house("1 Main St", "Tulsa", person("b", "")),
	}
	if _, err := generateSecretSantaAssignments(data, RulesConfig{}, testRNG(1)); err != nil {
		t.Fatalf("different households on the same street line should draw: %v", err)
	}
}

func TestInfeasibleInputs(t *testing.T) {
	cases := map[string]struct {
		data  []Address
		rules RulesConfig
		want  string
	}{
		"empty":         {nil, RulesConfig{}, "at least 2 participants"},
		"one person":    {[]Address{house("1 A", "X", person("a", ""))}, RulesConfig{}, "at least 2 participants"},
		"one household": {[]Address{house("1 A", "X", person("a", ""), person("b", ""))}, RulesConfig{}, `"allow_same_residence_exchange" to true`},
		"big household": {[]Address{
			house("1 A", "X", person("a", ""), person("b", ""), person("c", "")),
			house("2 B", "X", person("d", ""), person("e", "")),
		}, RulesConfig{}, "3 of the 5"},
		// Two people where one emails on behalf of the other: the only draw
		// would send the actor their own Santa.
		"actor pair": {[]Address{house("1 A", "X", person("a", "b"), person("b", ""))}, RulesConfig{AllowSameResidenceExchange: true}, "actor_id"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := generateSecretSantaAssignments(c.data, c.rules, testRNG(1))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want error containing %q, got %v", c.want, err)
			}
		})
	}
}

func TestExampleDataValidates(t *testing.T) {
	if _, err := loadData("example_data.json"); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRejectsBadEmail(t *testing.T) {
	p := person("a", "")
	p.Email = "not an email"
	err := validateData([]Address{house("1 A", "X", p)})
	if err == nil || !strings.Contains(err.Error(), "not a valid address") {
		t.Fatalf("got %v", err)
	}
}

func TestBuildMessage(t *testing.T) {
	sender, _ := mail.ParseAddress("Secret Santa <santa@example.com>")
	to := Person{Id: "z", PublicName: "Zoë Ångström", Email: "zoe@example.com"}
	msg, envelope, err := buildMessage(sender, to, "Secret Santa 🎁", []byte("<p>Hi</p>"), time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if envelope != "zoe@example.com" {
		t.Errorf("envelope recipient should be the bare address, got %q", envelope)
	}

	head, body, ok := bytes.Cut(msg, []byte("\r\n\r\n"))
	if !ok {
		t.Fatal("no blank line between headers and body")
	}
	for _, line := range strings.Split(string(head), "\r\n") {
		if strings.ContainsAny(line, "\n\r") || !strings.Contains(line, ": ") {
			t.Errorf("malformed header line %q", line)
		}
		if strings.HasSuffix(line, ";") {
			t.Errorf("header ends in a stray semicolon: %q", line)
		}
	}

	parsed, err := mail.ReadMessage(bytes.NewReader(msg))
	if err != nil {
		t.Fatalf("message does not parse: %v", err)
	}
	gotTo, err := parsed.Header.AddressList("To")
	if err != nil || len(gotTo) != 1 || gotTo[0].Name != "Zoë Ångström" || gotTo[0].Address != "zoe@example.com" {
		t.Errorf("To header round-trip failed: %v %v", gotTo, err)
	}
	subj, err := new(mimeDecoder).DecodeHeader(parsed.Header.Get("Subject"))
	if err != nil || subj != "Secret Santa 🎁" {
		t.Errorf("Subject round-trip failed: %q %v", subj, err)
	}
	if !bytes.Contains(body, []byte("<p>Hi</p>")) {
		t.Errorf("body missing html: %q", body)
	}
}

func TestSendPendingResumesAfterFailure(t *testing.T) {
	dir := t.TempDir()
	config := &Config{
		AssignmentsFile: filepath.Join(dir, "assignments.json"),
		SMTP:            SMTPConfig{Host: "smtp.example.com", Port: 587, SenderEmail: "Santa <santa@example.com>"},
	}
	data := familyData()
	as, err := generateSecretSantaAssignments(data, RulesConfig{}, testRNG(7))
	if err != nil {
		t.Fatal(err)
	}
	draw := newSavedDraw(as, drawFingerprint(data, RulesConfig{}))
	if err := saveDraw(config.AssignmentsFile, draw); err != nil {
		t.Fatal(err)
	}
	emails := make([]renderedEmail, len(as))
	for i, a := range as {
		emails[i] = renderedEmail{Assignment: a, HTML: []byte("<p>x</p>")}
	}

	var sentTo []string
	failAt := 3
	send := func(addr string, _ smtp.Auth, from, to string, _ []byte) (sendOutcome, error) {
		if from != "santa@example.com" || strings.ContainsAny(to, "<> ") {
			t.Fatalf("envelope must use bare addresses, got from=%q to=%q", from, to)
		}
		if len(sentTo) == failAt {
			failAt = -1
			return notSent, errors.New("boom")
		}
		sentTo = append(sentTo, to)
		return accepted, nil
	}

	if err := sendPending(config, draw, emails, send, false); err == nil || !strings.Contains(err.Error(), "run again") {
		t.Fatalf("expected a resumable failure, got %v", err)
	}
	if len(sentTo) != 3 {
		t.Fatalf("expected 3 sent before failure, got %d", len(sentTo))
	}

	// Second run: reload from disk, nothing redrawn, only the rest is sent.
	reloaded, err := loadSavedDraw(config.AssignmentsFile)
	if err != nil || reloaded.sentCount() != 3 {
		t.Fatalf("saved progress wrong: %v, sent=%d", err, reloaded.sentCount())
	}
	again, err := reloaded.resolve(createResidentMap(data), RulesConfig{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range as {
		if again[i].From.Person.Id != as[i].From.Person.Id || again[i].To.Person.Id != as[i].To.Person.Id {
			t.Fatal("resumed draw differs from the original")
		}
	}
	if err := sendPending(config, reloaded, emails, send, false); err != nil {
		t.Fatal(err)
	}
	if len(sentTo) != len(as) {
		t.Fatalf("expected %d total sends, got %d", len(as), len(sentTo))
	}

	info, err := os.Stat(config.AssignmentsFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("assignments file should be 0600, got %v %v", info.Mode().Perm(), err)
	}
}

func TestStaleDrawRejected(t *testing.T) {
	data := familyData()
	as, err := generateSecretSantaAssignments(data, RulesConfig{}, testRNG(3))
	if err != nil {
		t.Fatal(err)
	}
	draw := newSavedDraw(as, "")
	data[2].Residents = append(data[2].Residents, person("c3", ""))
	if _, err := draw.resolve(createResidentMap(data), RulesConfig{}); !errors.Is(err, errStaleDraw) {
		t.Fatalf("adding a person should invalidate the saved draw, got %v", err)
	}
}

func withEmail(p Person, email string) Person { p.Email = email; return p }

func TestSharedEmailValidation(t *testing.T) {
	cases := map[string]struct {
		people []Person
		ok     bool
	}{
		"not linked":                   {[]Person{withEmail(person("a", ""), "fam@example.com"), withEmail(person("b", ""), "fam@example.com")}, false},
		"case and spacing still match": {[]Person{withEmail(person("a", ""), "Fam@Example.com"), withEmail(person("b", ""), " fam@example.com ")}, false},
		"plus tag still matches":       {[]Person{withEmail(person("a", ""), "fam+mom@example.com"), withEmail(person("b", ""), "fam+dad@example.com")}, false},
		"plus tag vs untagged":         {[]Person{withEmail(person("a", ""), "Fam+Xmas@Example.com"), withEmail(person("b", ""), "fam@example.com")}, false},
		"plus tag on-behalf pair":      {[]Person{withEmail(person("a", "b"), "fam+a@example.com"), withEmail(person("b", ""), "fam+b@example.com")}, true},
		"display name still matches":   {[]Person{withEmail(person("a", ""), "Fam <fam@example.com>"), withEmail(person("b", ""), "fam@example.com")}, false},
		"on-behalf pair":               {[]Person{withEmail(person("a", "b"), "fam@example.com"), withEmail(person("b", ""), "FAM@example.com")}, true},
		"on-behalf pair, reversed":     {[]Person{withEmail(person("a", ""), "fam@example.com"), withEmail(person("b", "a"), "fam@example.com")}, true},
		"three on one inbox": {[]Person{
			withEmail(person("a", "b"), "fam@example.com"), withEmail(person("b", ""), "fam@example.com"), withEmail(person("c", ""), "fam@example.com"),
		}, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			data := []Address{house("1 A", "X", c.people...), house("2 B", "X", person("z1", ""), person("z2", ""))}
			err := validateData(data)
			if c.ok && err != nil {
				t.Fatalf("expected valid, got %v", err)
			}
			if !c.ok && (err == nil || !strings.Contains(err.Error(), "share the email address")) {
				t.Fatalf("expected shared-email error, got %v", err)
			}
		})
	}
}

func TestSharedInboxPairNeverDrawsEachOther(t *testing.T) {
	// a's email goes to b, and both read the same inbox, so neither may draw
	// the other in either direction.
	data := []Address{
		house("1 A St", "Mesa", withEmail(person("a", "b"), "fam@example.com"), withEmail(person("b", ""), "fam@example.com")),
		house("2 B St", "Mesa", person("c", ""), person("d", "")),
	}
	if err := validateData(data); err != nil {
		t.Fatal(err)
	}
	rules := RulesConfig{AllowSameResidenceExchange: true}
	for seed := uint64(0); seed < 5000; seed++ {
		as, err := generateSecretSantaAssignments(data, rules, testRNG(seed))
		if err != nil {
			t.Fatal(err)
		}
		checkDraw(t, data, rules, as)
		for _, a := range as {
			if a.From.Person.Id == "b" && a.To.Person.Id == "a" {
				t.Fatal("b drew a, so a would read b's email in the shared inbox")
			}
		}
	}
}

func TestSavedDrawCheckedForSharedInbox(t *testing.T) {
	data := []Address{
		house("1 A St", "Mesa", withEmail(person("a", "b"), "fam@example.com"), withEmail(person("b", ""), "fam@example.com")),
		house("2 B St", "Mesa", person("c", ""), person("d", "")),
	}
	// A draw from before this rule: b gives to a through their shared inbox.
	draw := &savedDraw{Assignments: []savedAssignment{
		{From: "a", To: "c"}, {From: "b", To: "a"}, {From: "c", To: "d"}, {From: "d", To: "b"},
	}}
	if _, err := draw.resolve(createResidentMap(data), RulesConfig{AllowSameResidenceExchange: true}); !errors.Is(err, errUnsafeDraw) {
		t.Fatalf("expected the saved draw to be refused, got %v", err)
	}
}

func TestRunStopsOnSharedEmailBeforeDrawing(t *testing.T) {
	dir := t.TempDir()
	dataFile := filepath.Join(dir, "data.json")
	assignments := filepath.Join(dir, "assignments.json")
	data := []Address{
		house("1 A St", "Mesa", withEmail(person("a", ""), "fam@example.com"), person("b", "")),
		house("2 B St", "Mesa", withEmail(person("c", ""), "FAM@example.com"), person("d", "")),
	}
	writeJSON(t, dataFile, data)
	cfgFile := filepath.Join(dir, "config.json")
	writeJSON(t, cfgFile, Config{
		DataFile:         dataFile,
		HTMLTemplateFile: "example_template.html",
		AssignmentsFile:  assignments,
		SMTP:             SMTPConfig{Enabled: true, Host: "unused.invalid", Port: 587, SenderEmail: "santa@example.com"},
	})

	err := run(cfgFile, runOptions{})
	if err == nil || !strings.Contains(err.Error(), "share the email address") {
		t.Fatalf("expected shared-email error, got %v", err)
	}
	if _, statErr := os.Stat(assignments); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("no draw should be saved when validation fails")
	}
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.WriteFile(path, []byte(toJson(v)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNormalizeEmail(t *testing.T) {
	cases := map[string]string{
		"jo@example.com":           "jo@example.com",
		"  JO@Example.COM ":        "jo@example.com",
		"Jo <jo+xmas@example.com>": "jo@example.com",
		"jo+a+b@example.com":       "jo@example.com",
		"jo.smith+tag@example.com": "jo.smith@example.com", // dots are kept
		"+tag@example.com":         "+tag@example.com",     // nothing before the + to keep
	}
	for in, want := range cases {
		if got := normalizeEmail(in); got != want {
			t.Errorf("normalizeEmail(%q) = %q, want %q", in, got, want)
		}
	}
	if normalizeEmail("jo.smith@example.com") == normalizeEmail("josmith@example.com") {
		t.Error("dots should not be ignored")
	}
}

func TestPlusTaggedInboxPairNeverDrawsEachOther(t *testing.T) {
	data := []Address{
		house("1 A St", "Mesa", withEmail(person("a", "b"), "fam+a@example.com"), withEmail(person("b", ""), "fam+b@example.com")),
		house("2 B St", "Mesa", person("c", ""), person("d", "")),
	}
	if err := validateData(data); err != nil {
		t.Fatal(err)
	}
	rules := RulesConfig{AllowSameResidenceExchange: true}
	for seed := uint64(0); seed < 2000; seed++ {
		as, err := generateSecretSantaAssignments(data, rules, testRNG(seed))
		if err != nil {
			t.Fatal(err)
		}
		checkDraw(t, data, rules, as)
	}
}

package main

import (
	"errors"
	"net"
	"net/smtp"
	"net/textproto"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSMTP runs a one-connection SMTP server on localhost. mode picks how it
// misbehaves: "ok", "accept-then-drop" (250 to the message, then hangs up
// before QUIT), "drop-after-data" (hangs up with no reply to the message),
// "reject-data" (554 to the message) or "reject-rcpt" (550 to RCPT).
func fakeSMTP(t *testing.T, mode string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		tp := textproto.NewConn(conn)
		tp.PrintfLine("220 fake")
		for {
			line, err := tp.ReadLine()
			if err != nil {
				return
			}
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			switch strings.ToUpper(fields[0]) {
			case "EHLO", "HELO":
				tp.PrintfLine("250 fake")
			case "MAIL":
				tp.PrintfLine("250 ok")
			case "RCPT":
				if mode == "reject-rcpt" {
					tp.PrintfLine("550 no such user")
				} else {
					tp.PrintfLine("250 ok")
				}
			case "DATA":
				tp.PrintfLine("354 go ahead")
				if _, err := tp.ReadDotBytes(); err != nil {
					return
				}
				switch mode {
				case "drop-after-data":
					return
				case "reject-data":
					tp.PrintfLine("554 rejected")
				case "accept-then-drop":
					tp.PrintfLine("250 queued")
					return
				default:
					tp.PrintfLine("250 queued")
				}
			case "QUIT":
				tp.PrintfLine("221 bye")
				return
			default:
				tp.PrintfLine("250 ok")
			}
		}
	}()
	return ln.Addr().String()
}

func TestSMTPSendOutcomes(t *testing.T) {
	cases := map[string]sendOutcome{
		"ok":               accepted,
		"accept-then-drop": accepted, // QUIT failing after a 250 must not count as a failure
		"drop-after-data":  unconfirmed,
		"reject-data":      notSent,
		"reject-rcpt":      notSent,
	}
	for mode, want := range cases {
		t.Run(mode, func(t *testing.T) {
			addr := fakeSMTP(t, mode)
			got, err := smtpSend(addr, nil, "santa@example.com", "jo@example.com", []byte("Subject: hi\r\n\r\nbody\r\n"))
			if got != want {
				t.Fatalf("outcome = %v (err %v), want %v", got, err, want)
			}
			if want == accepted && err != nil {
				t.Fatalf("accepted send should not return an error, got %v", err)
			}
			if want != accepted && err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func sendSetup(t *testing.T) (*Config, *savedDraw, []renderedEmail) {
	t.Helper()
	config := &Config{
		AssignmentsFile: filepath.Join(t.TempDir(), "assignments.json"),
		SMTP:            SMTPConfig{Host: "smtp.example.com", Port: 587, SenderEmail: "santa@example.com"},
	}
	data := familyData()
	as, err := generateSecretSantaAssignments(data, RulesConfig{}, testRNG(11))
	if err != nil {
		t.Fatal(err)
	}
	draw := newSavedDraw(as, drawFingerprint(data, RulesConfig{}))
	emails := make([]renderedEmail, len(as))
	for i, a := range as {
		emails[i] = renderedEmail{Assignment: a, HTML: []byte("<p>x</p>")}
	}
	return config, draw, emails
}

func TestUnconfirmedSendIsNotRepeated(t *testing.T) {
	config, draw, emails := sendSetup(t)
	unsure := emails[2].Assignment.Actor.Person.Email

	calls := map[string]int{}
	send := func(_ string, _ smtp.Auth, _, to string, _ []byte) (sendOutcome, error) {
		calls[to]++
		if to == unsure {
			return unconfirmed, errors.New("connection reset")
		}
		return accepted, nil
	}

	// First run: the unsure email doesn't stop the others.
	err := sendPending(config, draw, emails, send, false)
	if err == nil || !strings.Contains(err.Error(), "-mark-sent") {
		t.Fatalf("expected an unconfirmed report, got %v", err)
	}
	if draw.sentCount() != len(emails)-1 {
		t.Fatalf("expected %d sent, got %d", len(emails)-1, draw.sentCount())
	}

	// Rerun from disk: nothing is sent again.
	reloaded, err := loadSavedDraw(config.AssignmentsFile)
	if err != nil {
		t.Fatal(err)
	}
	if ids := reloaded.unconfirmed(); len(ids) != 1 || ids[0] != emails[2].Assignment.From.Person.Id {
		t.Fatalf("unconfirmed not saved: %v", ids)
	}
	before := len(calls)
	total := 0
	for _, n := range calls {
		total += n
	}
	if err := sendPending(config, reloaded, emails, send, false); err == nil {
		t.Fatal("expected the unconfirmed email to still be reported")
	}
	after := 0
	for _, n := range calls {
		after += n
	}
	if after != total || len(calls) != before {
		t.Fatalf("a rerun sent %d more emails, want 0", after-total)
	}

	// -mark-sent clears it.
	if err := reloaded.markSent([]string{emails[2].Assignment.From.Person.Id}); err != nil {
		t.Fatal(err)
	}
	if err := sendPending(config, reloaded, emails, send, false); err != nil {
		t.Fatalf("after -mark-sent the run should finish, got %v", err)
	}
	if calls[unsure] != 1 {
		t.Fatalf("unsure email sent %d times, want 1", calls[unsure])
	}
	if err := reloaded.markSent([]string{"nobody"}); err == nil {
		t.Fatal("-mark-sent with an unknown id should fail")
	}
}

func TestResendUnconfirmedSendsAgain(t *testing.T) {
	config, draw, emails := sendSetup(t)
	unsure := emails[0].Assignment.Actor.Person.Email
	tries := 0
	send := func(_ string, _ smtp.Auth, _, to string, _ []byte) (sendOutcome, error) {
		if to == unsure {
			tries++
			if tries == 1 {
				return unconfirmed, errors.New("timeout")
			}
		}
		return accepted, nil
	}
	_ = sendPending(config, draw, emails, send, false)
	if err := sendPending(config, draw, emails, send, true); err != nil {
		t.Fatal(err)
	}
	if tries != 2 || draw.sentCount() != len(emails) || len(draw.unconfirmed()) != 0 {
		t.Fatalf("tries=%d sent=%d unconfirmed=%v", tries, draw.sentCount(), draw.unconfirmed())
	}
}

// --- saved draw vs. changed details ---

func findPerson(data []Address, id string) *Person {
	for i := range data {
		for j := range data[i].Residents {
			if data[i].Residents[j].Id == id {
				return &data[i].Residents[j]
			}
		}
	}
	return nil
}

func drawConfig(t *testing.T, rules RulesConfig) *Config {
	return &Config{AssignmentsFile: filepath.Join(t.TempDir(), "assignments.json"), Rules: rules}
}

func makeSavedDraw(t *testing.T, config *Config, data []Address) *savedDraw {
	t.Helper()
	if _, _, err := loadOrCreateDraw(config, data, createResidentMap(data)); err != nil {
		t.Fatal(err)
	}
	d, err := loadSavedDraw(config.AssignmentsFile)
	if err != nil || d == nil {
		t.Fatal(err)
	}
	return d
}

func recipientOf(d *savedDraw, giver string) string {
	for _, a := range d.Assignments {
		if a.From == giver {
			return a.To
		}
	}
	return ""
}

func markFirstSent(t *testing.T, config *Config, d *savedDraw) {
	t.Helper()
	d.Assignments[0].Sent = true
	if err := saveDraw(config.AssignmentsFile, d); err != nil {
		t.Fatal(err)
	}
}

func TestDryRunThenOnBehalfChangeIsRefused(t *testing.T) {
	// The review's case: dry run, then someone's email is redirected to the
	// person they drew.
	data := familyData()
	config := drawConfig(t, RulesConfig{})
	d := makeSavedDraw(t, config, data)
	findPerson(data, "c1").ActorId = recipientOf(d, "c1")

	_, _, err := loadOrCreateDraw(config, data, createResidentMap(data))
	if !errors.Is(err, errUnsafeDraw) {
		t.Fatalf("expected the saved draw to be refused, got %v", err)
	}
}

func TestEmailRedirectToRecipientInboxRefusedEvenAfterSends(t *testing.T) {
	data := familyData()
	config := drawConfig(t, RulesConfig{})
	d := makeSavedDraw(t, config, data)
	markFirstSent(t, config, d)

	// Point c2's email at the inbox of the person c2 drew.
	to := findPerson(data, recipientOf(d, "c2"))
	findPerson(data, "c2").Email = strings.Replace(to.Email, "@", "+c2@", 1)
	findPerson(data, "c2").ActorId = to.Id // shared inbox is only valid for an on-behalf pair

	_, _, err := loadOrCreateDraw(config, data, createResidentMap(data))
	if !errors.Is(err, errUnsafeDraw) {
		t.Fatalf("expected the saved draw to be refused, got %v", err)
	}
}

func TestHarmlessChangeBeforeAnySendIsRefused(t *testing.T) {
	data := familyData()
	config := drawConfig(t, RulesConfig{})
	makeSavedDraw(t, config, data)
	findPerson(data, "b3").Email = "new-b3@example.com"

	_, _, err := loadOrCreateDraw(config, data, createResidentMap(data))
	if !errors.Is(err, errChangedBeforeSend) {
		t.Fatalf("expected a redraw to be required, got %v", err)
	}
}

func TestHarmlessChangeAfterSendsKeepsDraw(t *testing.T) {
	data := familyData()
	config := drawConfig(t, RulesConfig{})
	d := makeSavedDraw(t, config, data)
	markFirstSent(t, config, d)
	findPerson(data, "b3").Email = "fixed-typo-b3@example.com"

	as, _, err := loadOrCreateDraw(config, data, createResidentMap(data))
	if err != nil {
		t.Fatalf("a safe fix after sends should keep the draw, got %v", err)
	}
	for i, a := range as {
		if a.From.Person.Id != d.Assignments[i].From || a.To.Person.Id != d.Assignments[i].To {
			t.Fatal("pairings changed")
		}
	}
	reloaded, _ := loadSavedDraw(config.AssignmentsFile)
	if reloaded.Fingerprint != drawFingerprint(data, RulesConfig{}) {
		t.Fatal("fingerprint should be updated after the change is accepted")
	}
}

func TestRuleChangeRecheckedAfterSends(t *testing.T) {
	// Drawn with same-household pairs allowed; then the rule is turned off.
	data := []Address{
		house("1 A St", "Mesa", person("a", ""), person("b", "")),
		house("2 B St", "Mesa", person("c", ""), person("d", "")),
	}
	config := drawConfig(t, RulesConfig{AllowSameResidenceExchange: true})
	d := &savedDraw{
		Fingerprint: drawFingerprint(data, config.Rules),
		Assignments: []savedAssignment{{From: "a", To: "b", Sent: true}, {From: "b", To: "c"}, {From: "c", To: "d"}, {From: "d", To: "a"}},
	}
	if err := saveDraw(config.AssignmentsFile, d); err != nil {
		t.Fatal(err)
	}
	config.Rules.AllowSameResidenceExchange = false

	_, _, err := loadOrCreateDraw(config, data, createResidentMap(data))
	if !errors.Is(err, errUnsafeDraw) {
		t.Fatalf("expected the same-household pair to be refused, got %v", err)
	}
}

func TestOldDrawWithoutFingerprintIsRefusedBeforeSends(t *testing.T) {
	data := familyData()
	config := drawConfig(t, RulesConfig{})
	d := makeSavedDraw(t, config, data)
	d.Fingerprint = ""
	if err := saveDraw(config.AssignmentsFile, d); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadOrCreateDraw(config, data, createResidentMap(data)); !errors.Is(err, errChangedBeforeSend) {
		t.Fatalf("got %v", err)
	}
}

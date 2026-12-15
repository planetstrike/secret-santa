package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// savedDraw is the draw written to disk before any email goes out, so a failed
// send can be retried without redrawing (which would leave the people already
// emailed with stale pairings).
//
// Anyone who opens this file sees every pairing.
type savedDraw struct {
	// Fingerprint of the participant details and rules the draw was made from.
	Fingerprint string            `json:"fingerprint"`
	Assignments []savedAssignment `json:"assignments"`
}

type savedAssignment struct {
	From string `json:"from"`
	To   string `json:"to"`
	Sent bool   `json:"sent"`
	// Unconfirmed means the connection failed after the message was handed to
	// the mail server, so it may or may not have been delivered. These are not
	// resent automatically.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
}

func newSavedDraw(assignments []SecretSantaAssignment, fingerprint string) *savedDraw {
	d := &savedDraw{Fingerprint: fingerprint, Assignments: make([]savedAssignment, len(assignments))}
	for i, a := range assignments {
		d.Assignments[i] = savedAssignment{From: a.From.Person.Id, To: a.To.Person.Id}
	}
	return d
}

func (d *savedDraw) sentCount() int {
	n := 0
	for _, a := range d.Assignments {
		if a.Sent {
			n++
		}
	}
	return n
}

func (d *savedDraw) unconfirmed() []string {
	var ids []string
	for _, a := range d.Assignments {
		if a.Unconfirmed && !a.Sent {
			ids = append(ids, a.From)
		}
	}
	return ids
}

// anyEmailOut reports whether any email from this draw was sent or may have been.
func (d *savedDraw) anyEmailOut() bool {
	return d.sentCount() > 0 || len(d.unconfirmed()) > 0
}

// markSent records givers whose email the organizer has confirmed arrived.
func (d *savedDraw) markSent(giverIDs []string) error {
	for _, id := range giverIDs {
		found := false
		for i := range d.Assignments {
			if d.Assignments[i].From == id {
				d.Assignments[i].Sent = true
				d.Assignments[i].Unconfirmed = false
				found = true
			}
		}
		if !found {
			return fmt.Errorf("-mark-sent: %q is not a giver in the saved draw", id)
		}
	}
	return nil
}

// drawFingerprint hashes everything that decides who may draw whom and where
// each email goes: the people, their actor_id, email and household, and the rules.
func drawFingerprint(addresses []Address, rules RulesConfig) string {
	var lines []string
	for _, a := range addresses {
		for _, p := range a.Residents {
			lines = append(lines, strings.Join([]string{
				p.Id, p.ActorId, normalizeEmail(p.Email), householdKey(a),
			}, "\x1f"))
		}
	}
	slices.Sort(lines)
	lines = append(lines, "allow_same_residence_exchange="+strconv.FormatBool(rules.AllowSameResidenceExchange))

	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// resolve turns the saved ids back into assignments and re-checks every pairing
// rule against the current data file, so an edited actor_id, email or address
// can't turn a saved draw into one that tells someone their own Secret Santa.
func (d *savedDraw) resolve(byID map[string]Resident, rules RulesConfig) ([]SecretSantaAssignment, error) {
	saved := make([]string, 0, len(d.Assignments))
	received := make([]string, 0, len(d.Assignments))
	out := make([]SecretSantaAssignment, 0, len(d.Assignments))

	for _, a := range d.Assignments {
		from, okFrom := byID[a.From]
		to, okTo := byID[a.To]
		if !okFrom || !okTo {
			return nil, errStaleDraw
		}
		actor := actorFor(from, byID)
		if !canGive(from, to, actor.Person, rules) {
			return nil, fmt.Errorf("%w (giver %q)", errUnsafeDraw, a.From)
		}
		saved = append(saved, a.From)
		received = append(received, a.To)
		out = append(out, SecretSantaAssignment{From: from, To: to, Actor: actor})
	}

	current := make([]string, 0, len(byID))
	for id := range byID {
		current = append(current, id)
	}
	slices.Sort(saved)
	slices.Sort(received)
	slices.Sort(current)
	if !slices.Equal(saved, current) || !slices.Equal(received, current) {
		return nil, errStaleDraw
	}

	return out, nil
}

var (
	errUnsafeDraw = errors.New("the saved draw breaks a pairing rule with the current data file and settings (for example, an email would now reach the person it names as the recipient). Delete the assignments file to draw again")

	errStaleDraw = errors.New("the saved draw doesn't match the people in the data file. Delete the assignments file to draw again")

	errChangedBeforeSend = errors.New("people's details or the rules changed since this draw was made, and no email from it has gone out yet. Delete the assignments file to draw again with the current details")
)

func loadSavedDraw(path string) (*savedDraw, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading saved draw %q: %w", path, err)
	}

	var d savedDraw
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("parsing saved draw %q: %w", path, err)
	}
	return &d, nil
}

// saveDraw writes the draw atomically and readable only by the owner.
func saveDraw(path string, d *savedDraw) error {
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".assignments-*.json")
	if err != nil {
		return fmt.Errorf("saving draw: %w", err)
	}
	defer os.Remove(tmp.Name())

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("saving draw: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("saving draw: %w", err)
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return fmt.Errorf("saving draw: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("saving draw: %w", err)
	}
	return nil
}

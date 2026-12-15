package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// savedDraw is the draw written to disk before any email goes out, so a failed
// send can be retried without redrawing (which would leave the people already
// emailed with stale pairings).
//
// Anyone who opens this file sees every pairing.
type savedDraw struct {
	Assignments []savedAssignment `json:"assignments"`
}

type savedAssignment struct {
	From string `json:"from"`
	To   string `json:"to"`
	Sent bool   `json:"sent"`
}

func newSavedDraw(assignments []SecretSantaAssignment) *savedDraw {
	d := &savedDraw{Assignments: make([]savedAssignment, len(assignments))}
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

// resolve turns the saved ids back into assignments, and refuses a draw that no
// longer matches the data file.
func (d *savedDraw) resolve(byID map[string]Resident) ([]SecretSantaAssignment, error) {
	saved := make([]string, 0, len(d.Assignments))
	out := make([]SecretSantaAssignment, 0, len(d.Assignments))

	for _, a := range d.Assignments {
		from, okFrom := byID[a.From]
		to, okTo := byID[a.To]
		if !okFrom || !okTo {
			return nil, errStaleDraw
		}
		actor := actorFor(from, byID)
		// A draw saved before the shared-inbox rule, or before an email or
		// actor_id was edited, could send someone their own Secret Santa.
		if from.Person.Id == to.Person.Id || actor.Person.Id == to.Person.Id ||
			normalizeEmail(actor.Person.Email) == normalizeEmail(to.Person.Email) {
			return nil, errUnsafeDraw
		}
		saved = append(saved, a.From)
		out = append(out, SecretSantaAssignment{From: from, To: to, Actor: actor})
	}

	current := make([]string, 0, len(byID))
	for id := range byID {
		current = append(current, id)
	}
	slices.Sort(saved)
	slices.Sort(current)
	if !slices.Equal(saved, current) {
		return nil, errStaleDraw
	}

	return out, nil
}

var errUnsafeDraw = errors.New("the saved draw would send someone the email that names their own Secret Santa (shared email or actor_id). Delete the assignments file to draw again")

var errStaleDraw = errors.New("the saved draw doesn't match the people in the data file. Delete the assignments file to draw again")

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

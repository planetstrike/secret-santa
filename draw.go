package main

import (
	crand "crypto/rand"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"unicode"
)

const maxDrawAttempts = 10000

// seed returns a fresh 32-byte seed from the OS random source.
func seed() [32]byte {
	var s [32]byte
	if _, err := crand.Read(s[:]); err != nil {
		panic(fmt.Sprintf("reading random seed: %v", err))
	}
	return s
}

// householdKey identifies a household by its full, normalized mailing address,
// so "45 Beech Ave." and "45 beech ave" match while the same street line in two
// different cities does not.
func householdKey(a Address) string {
	return strings.Join([]string{
		normalize(a.Address), normalize(a.City), normalize(a.State), normalize(a.Zipcode),
	}, "|")
}

func normalize(s string) string {
	var b strings.Builder
	gap := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if gap && b.Len() > 0 {
				b.WriteByte(' ')
			}
			gap = false
			b.WriteRune(r)
			continue
		}
		gap = true
	}
	return b.String()
}

// canGive reports whether from may be assigned to buy for to. deliverTo is
// the person whose inbox gets from's email (their actor, or from themselves).
func canGive(from, to Resident, deliverTo Person, rules RulesConfig) bool {
	if from.Person.Id == to.Person.Id {
		return false
	}
	// If the email naming to as the recipient lands in to's own inbox (they are
	// from's actor, or share an inbox with them), to learns their Secret Santa.
	if deliverTo.Id == to.Person.Id || normalizeEmail(deliverTo.Email) == normalizeEmail(to.Person.Email) {
		return false
	}
	if !rules.AllowSameResidenceExchange && householdKey(from.Address) == householdKey(to.Address) {
		return false
	}
	return true
}

// checkFeasible rejects inputs where no valid draw can exist, instead of
// retrying until the attempt limit.
func checkFeasible(residents []Resident, rules RulesConfig) error {
	n := len(residents)
	if n < 2 {
		return fmt.Errorf("need at least 2 participants, found %d", n)
	}
	if !rules.AllowSameResidenceExchange {
		counts := map[string]int{}
		largest := 0
		for _, r := range residents {
			k := householdKey(r.Address)
			counts[k]++
			largest = max(largest, counts[k])
		}
		// Each member of the largest household must buy for someone outside it,
		// and each outsider can only be drawn once.
		if largest*2 > n {
			return fmt.Errorf(`one household has %d of the %d participants, so no draw can avoid same-household pairs. Set "allow_same_residence_exchange" to true or add participants`, largest, n)
		}
	}
	return nil
}

func generateSecretSantaAssignments(addresses []Address, rules RulesConfig, rng *rand.Rand) ([]SecretSantaAssignment, error) {
	byID := createResidentMap(addresses)
	residents := sortedResidents(byID)

	if err := checkFeasible(residents, rules); err != nil {
		return nil, err
	}

	for attempt := 0; attempt < maxDrawAttempts; attempt++ {
		if assignments, ok := attemptSecretSantaAssignments(residents, byID, rules, rng); ok {
			return assignments, nil
		}
		printlnDebug("Reattempting assignment...")
	}

	if !rules.AllowSameResidenceExchange {
		return nil, errors.New(`could not find a valid draw. Try setting "allow_same_residence_exchange" to true`)
	}
	return nil, errors.New("could not find a valid draw with these participants and actor_id settings")
}

// attemptSecretSantaAssignments makes one random draw: givers in random order,
// each taking a random valid recipient from those not yet drawn. It returns
// false on a dead end so the caller can start over.
func attemptSecretSantaAssignments(residents []Resident, byID map[string]Resident, rules RulesConfig, rng *rand.Rand) ([]SecretSantaAssignment, bool) {
	givers := slices.Clone(residents)
	rng.Shuffle(len(givers), func(i, j int) { givers[i], givers[j] = givers[j], givers[i] })

	remaining := slices.Clone(residents)
	assignments := make([]SecretSantaAssignment, 0, len(givers))
	candidates := make([]int, 0, len(remaining))

	for _, from := range givers {
		actor := actorFor(from, byID)
		candidates = candidates[:0]
		for i, to := range remaining {
			if canGive(from, to, actor.Person, rules) {
				candidates = append(candidates, i)
			}
		}
		if len(candidates) == 0 {
			return nil, false
		}

		pick := candidates[rng.IntN(len(candidates))]
		to := remaining[pick]
		remaining = slices.Delete(remaining, pick, pick+1)

		assignments = append(assignments, SecretSantaAssignment{
			From:  from,
			To:    to,
			Actor: actor,
		})
	}

	return assignments, true
}

func actorFor(from Resident, byID map[string]Resident) Resident {
	if from.Person.ActorId != "" {
		return byID[from.Person.ActorId]
	}
	return from
}

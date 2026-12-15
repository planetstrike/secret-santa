package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/mail"
	"os"
	"slices"
	"strings"
)

// Environment variable that, when set, overrides smtp.password so the real
// password never has to live in config.json.
const smtpPasswordEnv = "SECRET_SANTA_SMTP_PASSWORD"

const defaultAssignmentsFile = "assignments.json"

func main() {
	if len(os.Args) < 2 {
		fmt.Println("Please provide a configuration json file (config.json)")
		fmt.Println("example: secret-santa config.json")
		os.Exit(2)
	}

	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run(configFileName string) error {
	config, err := loadConfig(configFileName)
	if err != nil {
		return err
	}
	globalConfig = *config

	addresses, err := loadData(config.DataFile)
	if err != nil {
		return err
	}
	residents := createResidentMap(addresses)

	assignments, draw, err := loadOrCreateDraw(config, addresses, residents)
	if err != nil {
		return err
	}

	// Render every email before sending any, so a template error can't leave
	// the exchange half-sent.
	emails, err := renderEmails(assignments, config.HTMLTemplateFile)
	if err != nil {
		return err
	}

	if config.WriteHtmlFiles {
		if err := writeHTMLFiles(emails); err != nil {
			return err
		}
	}

	if !config.SMTP.Enabled {
		fmt.Println("SMTP is disabled, so no emails were sent. The draw is saved in", config.AssignmentsFile)
		return nil
	}

	return sendPending(config, draw, emails, smtpSender)
}

func loadOrCreateDraw(config *Config, addresses []Address, residents map[string]Resident) ([]SecretSantaAssignment, *savedDraw, error) {
	draw, err := loadSavedDraw(config.AssignmentsFile)
	if err != nil {
		return nil, nil, err
	}

	if draw != nil {
		assignments, err := draw.resolve(residents)
		if err != nil {
			return nil, nil, err
		}
		fmt.Printf("Reusing the saved draw in %s (%d of %d emails already sent). Delete that file to draw again.\n",
			config.AssignmentsFile, draw.sentCount(), len(draw.Assignments))
		return assignments, draw, nil
	}

	assignments, err := generateSecretSantaAssignments(addresses, config.Rules, rand.New(rand.NewChaCha8(seed())))
	if err != nil {
		return nil, nil, err
	}

	draw = newSavedDraw(assignments)
	if err := saveDraw(config.AssignmentsFile, draw); err != nil {
		return nil, nil, err
	}
	return assignments, draw, nil
}

var globalConfig Config

func loadConfig(filename string) (*Config, error) {
	fileData, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("reading configuration file %q: %w", filename, err)
	}

	var config Config
	if err := json.Unmarshal(fileData, &config); err != nil {
		return nil, fmt.Errorf("parsing configuration file %q: %w", filename, err)
	}

	if config.AssignmentsFile == "" {
		config.AssignmentsFile = defaultAssignmentsFile
	}
	if pw := os.Getenv(smtpPasswordEnv); pw != "" {
		config.SMTP.Password = pw
	}

	return &config, nil
}

func printlnDebug(a ...any) {
	if globalConfig.EnableDebugMessages {
		fmt.Println(a...)
	}
}

func loadData(fileName string) ([]Address, error) {
	fileData, err := os.ReadFile(fileName)
	if err != nil {
		return nil, fmt.Errorf("loading data file: %w", err)
	}

	var addresses []Address
	if err := json.Unmarshal(fileData, &addresses); err != nil {
		return nil, fmt.Errorf("parsing data file: %w", err)
	}

	if err := validateData(addresses); err != nil {
		return nil, err
	}

	return addresses, nil
}

func validateData(addresses []Address) error {
	residentMap := createResidentMap(addresses)
	idMap := make(map[string]bool, len(residentMap))

	for _, address := range addresses {
		if strings.TrimSpace(address.Address) == "" {
			return dataError("Missing \"address\"", address)
		}
		if strings.TrimSpace(address.City) == "" {
			return dataError("Missing \"city\"", address)
		}
		if strings.TrimSpace(address.State) == "" {
			return dataError("Missing \"state\"", address)
		}
		if strings.TrimSpace(address.Zipcode) == "" {
			return dataError("Missing \"zipcode\"", address)
		}

		for _, person := range address.Residents {
			if strings.TrimSpace(person.Id) == "" {
				return dataError(fmt.Sprintf("Resident missing \"id\" under Address %q", address.Address), person)
			}
			if idMap[person.Id] {
				return dataError(fmt.Sprintf("Resident \"id\" value %q must be unique", person.Id), person)
			}
			idMap[person.Id] = true

			if strings.TrimSpace(person.FirstName) == "" {
				return dataError(fmt.Sprintf("Resident missing \"first_name\" under Address %q", address.Address), person)
			}
			if strings.TrimSpace(person.LastName) == "" {
				return dataError(fmt.Sprintf("Resident missing \"last_name\" under Address %q", address.Address), person)
			}
			if strings.TrimSpace(person.PublicName) == "" {
				return dataError(fmt.Sprintf("Resident missing \"public_name\" under Address %q", address.Address), person)
			}
			if strings.TrimSpace(person.Email) == "" {
				return dataError(fmt.Sprintf("Resident missing \"email\" under Address %q", address.Address), person)
			}
			if _, err := mail.ParseAddress(person.Email); err != nil {
				return dataError(fmt.Sprintf("Resident \"email\" %q is not a valid address (%v)", person.Email, err), person)
			}

			if person.ActorId != "" {
				if person.ActorId == person.Id {
					return dataError(fmt.Sprintf("\"actor_id\" %q must be different from \"id\"", person.ActorId), person)
				}
				if _, exists := residentMap[person.ActorId]; !exists {
					return dataError(fmt.Sprintf("\"actor_id\" %q must be an existing \"id\" value from a different person", person.ActorId), person)
				}
			}
		}
	}
	return validateSharedEmails(addresses)
}

// validateSharedEmails allows two people to share an email address only when
// one of them buys on behalf of the other (actor_id). Anyone else sharing an
// inbox could read the email that names them as a recipient.
func validateSharedEmails(addresses []Address) error {
	byEmail := map[string][]Person{}
	var order []string
	for _, address := range addresses {
		for _, person := range address.Residents {
			key := normalizeEmail(person.Email)
			if _, seen := byEmail[key]; !seen {
				order = append(order, key)
			}
			byEmail[key] = append(byEmail[key], person)
		}
	}

	for _, key := range order {
		people := byEmail[key]
		if len(people) < 2 {
			continue
		}
		if len(people) == 2 && actorLinked(people[0], people[1]) {
			continue
		}
		ids := make([]string, len(people))
		for i, p := range people {
			ids[i] = fmt.Sprintf("%q", p.Id)
		}
		return fmt.Errorf("data file error: %s share the email address %q. Two people may share an email only when one buys on behalf of the other (one's \"actor_id\" is the other's \"id\")",
			strings.Join(ids, ", "), key)
	}
	return nil
}

func actorLinked(a, b Person) bool {
	return a.ActorId == b.Id || b.ActorId == a.Id
}

// normalizeEmail returns the bare address in lower case with any "+tag"
// removed from the part before the @, so "Jo <JO+xmas@x.com>" and
// " jo@x.com" compare equal. Dots are left alone.
func normalizeEmail(s string) string {
	if addr, err := mail.ParseAddress(s); err == nil {
		s = addr.Address
	}
	s = strings.ToLower(strings.TrimSpace(s))
	at := strings.LastIndex(s, "@")
	if at < 0 {
		return s
	}
	local, domain := s[:at], s[at:]
	if plus := strings.Index(local, "+"); plus > 0 {
		local = local[:plus]
	}
	return local + domain
}

func dataError(message string, value any) error {
	return fmt.Errorf("data file error: %s\nJSON:\n%s", message, toJson(value))
}

func toJson(a any) string {
	bytes, _ := json.MarshalIndent(a, "", "\t")
	return string(bytes)
}

func createResidentMap(addresses []Address) map[string]Resident {
	residents := make(map[string]Resident)
	for _, address := range addresses {
		for _, person := range address.Residents {
			residents[person.Id] = Resident{
				Person:  person,
				Address: address,
			}
		}
	}
	return residents
}

// sortedResidents returns residents in a stable order (by id) so the draw only
// depends on the random source, not on map iteration order.
func sortedResidents(residents map[string]Resident) []Resident {
	out := make([]Resident, 0, len(residents))
	for _, r := range residents {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Resident) int { return strings.Compare(a.Person.Id, b.Person.Id) })
	return out
}

type Config struct {
	DataFile            string      `json:"data_file"`
	HTMLTemplateFile    string      `json:"html_template_file"`
	AssignmentsFile     string      `json:"assignments_file"`
	EnableDebugMessages bool        `json:"enable_debug_messages"`
	WriteHtmlFiles      bool        `json:"write_html_files"`
	Rules               RulesConfig `json:"rules"`
	SMTP                SMTPConfig  `json:"smtp"`
}

type SMTPConfig struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	UserName    string `json:"user_name"`
	Password    string `json:"password"`
	SenderEmail string `json:"sender_email"`
	Subject     string `json:"subject"`
}

type RulesConfig struct {
	AllowSameResidenceExchange bool `json:"allow_same_residence_exchange"`
}

type Address struct {
	Address   string   `json:"address"`
	City      string   `json:"city"`
	State     string   `json:"state"`
	Zipcode   string   `json:"zipcode"`
	Residents []Person `json:"residents"`
}

type Person struct {
	Id         string `json:"id"`
	ActorId    string `json:"actor_id"`
	FirstName  string `json:"first_name"`
	LastName   string `json:"last_name"`
	PublicName string `json:"public_name"`
	Email      string `json:"email"`
}

type Resident struct {
	Person  Person
	Address Address
}

type SecretSantaAssignment struct {
	From  Resident
	To    Resident
	Actor Resident
}

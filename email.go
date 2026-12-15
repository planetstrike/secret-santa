package main

import (
	"bytes"
	"fmt"
	"html/template"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

type renderedEmail struct {
	Assignment SecretSantaAssignment
	HTML       []byte
}

// sendFunc matches smtp.SendMail so tests can swap it out.
type sendFunc func(addr string, a smtp.Auth, from string, to []string, msg []byte) error

var smtpSender sendFunc = smtp.SendMail

// renderEmails parses the template once and renders every email up front.
func renderEmails(assignments []SecretSantaAssignment, templateFile string) ([]renderedEmail, error) {
	tmpl, err := template.ParseFiles(templateFile)
	if err != nil {
		return nil, fmt.Errorf("reading email template: %w", err)
	}

	emails := make([]renderedEmail, 0, len(assignments))
	for _, a := range assignments {
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, a); err != nil {
			return nil, fmt.Errorf("rendering email for %q: %w", a.From.Person.Id, err)
		}
		emails = append(emails, renderedEmail{Assignment: a, HTML: buf.Bytes()})
	}
	return emails, nil
}

// writeHTMLFiles saves each rendered email to output_html/. These files show
// every pairing.
func writeHTMLFiles(emails []renderedEmail) error {
	const folder = "output_html"
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", folder, err)
	}
	for _, e := range emails {
		name := filepath.Join(folder, e.Assignment.From.Person.Id+".html")
		fmt.Println("Writing", name)
		if err := os.WriteFile(name, e.HTML, 0o600); err != nil {
			return fmt.Errorf("writing %s: %w", name, err)
		}
	}
	return nil
}

// sendPending sends every email not yet marked sent, saving progress after each
// one so a failure can be retried by running the program again.
func sendPending(config *Config, draw *savedDraw, emails []renderedEmail, send sendFunc) error {
	sender, err := mail.ParseAddress(config.SMTP.SenderEmail)
	if err != nil {
		return fmt.Errorf("smtp.sender_email %q is not a valid address: %w", config.SMTP.SenderEmail, err)
	}

	host := net.JoinHostPort(config.SMTP.Host, strconv.Itoa(config.SMTP.Port))
	auth := smtp.PlainAuth("", config.SMTP.UserName, config.SMTP.Password, config.SMTP.Host)

	for i, e := range emails {
		if draw.Assignments[i].Sent {
			continue
		}

		recipient := e.Assignment.Actor.Person
		msg, envelopeTo, err := buildMessage(sender, recipient, config.SMTP.Subject, e.HTML, time.Now())
		if err != nil {
			return err
		}

		if err := send(host, auth, sender.Address, []string{envelopeTo}, msg); err != nil {
			return fmt.Errorf("sending email %d of %d (giver %q): %w. %d sent so far; run again to send the rest",
				i+1, len(emails), e.Assignment.From.Person.Id, err, draw.sentCount())
		}

		draw.Assignments[i].Sent = true
		if err := saveDraw(config.AssignmentsFile, draw); err != nil {
			return fmt.Errorf("email for giver %q was sent but progress couldn't be saved: %w", e.Assignment.From.Person.Id, err)
		}
		printlnDebug("Sent email to", envelopeTo, "for giver", e.Assignment.From.Person.Id)
	}

	fmt.Printf("All %d emails sent.\n", len(emails))
	return nil
}

// buildMessage returns the full RFC 5322 message and the bare envelope
// recipient address.
func buildMessage(sender *mail.Address, to Person, subject string, html []byte, now time.Time) ([]byte, string, error) {
	toAddr, err := mail.ParseAddress(to.Email)
	if err != nil {
		return nil, "", fmt.Errorf("email %q for %q is not a valid address: %w", to.Email, to.Id, err)
	}
	header := mail.Address{Name: to.PublicName, Address: toAddr.Address}

	var msg bytes.Buffer
	writeHeader := func(k, v string) { fmt.Fprintf(&msg, "%s: %s\r\n", k, v) }
	writeHeader("From", sender.String())
	writeHeader("To", header.String())
	writeHeader("Subject", mime.QEncoding.Encode("utf-8", subject))
	writeHeader("Date", now.Format(time.RFC1123Z))
	writeHeader("MIME-Version", "1.0")
	writeHeader("Content-Type", `text/html; charset="UTF-8"`)
	writeHeader("Content-Transfer-Encoding", "quoted-printable")
	msg.WriteString("\r\n")

	qp := quotedprintable.NewWriter(&msg)
	if _, err := qp.Write(html); err != nil {
		return nil, "", err
	}
	if err := qp.Close(); err != nil {
		return nil, "", err
	}

	return msg.Bytes(), toAddr.Address, nil
}

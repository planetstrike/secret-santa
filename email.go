package main

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"html/template"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type renderedEmail struct {
	Assignment SecretSantaAssignment
	HTML       []byte
}

// sendOutcome says whether the mail server took responsibility for a message.
type sendOutcome int

const (
	// notSent: the server refused the message or the connection failed before
	// the message was complete, so it's safe to try again.
	notSent sendOutcome = iota
	// accepted: the server replied 250 to the end of the message.
	accepted
	// unconfirmed: the whole message reached the server but no reply came back,
	// so it may have been delivered. Sending again could send it twice.
	unconfirmed
)

// sendFunc delivers one message to one recipient. Tests swap it out.
type sendFunc func(addr string, a smtp.Auth, from, to string, msg []byte) (sendOutcome, error)

// smtpSend does what smtp.SendMail does, but reports whether the server
// accepted the message before anything went wrong. smtp.SendMail returns an
// error for a failed QUIT after the server already accepted the message, which
// made every rerun send that email again.
func smtpSend(addr string, a smtp.Auth, from, to string, msg []byte) (sendOutcome, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return notSent, err
	}

	c, err := smtp.Dial(addr)
	if err != nil {
		return notSent, err
	}
	defer c.Close()

	if err := c.Hello("localhost"); err != nil {
		return notSent, err
	}
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return notSent, err
		}
	}
	if a != nil {
		if ok, _ := c.Extension("AUTH"); ok {
			if err := c.Auth(a); err != nil {
				return notSent, err
			}
		}
	}
	if err := c.Mail(from); err != nil {
		return notSent, err
	}
	if err := c.Rcpt(to); err != nil {
		return notSent, err
	}
	w, err := c.Data()
	if err != nil {
		return notSent, err
	}
	// If the connection drops while the message is still being written, the
	// server never saw the end of it and discards it.
	if _, err := w.Write(msg); err != nil {
		return notSent, err
	}

	// Close sends the end-of-message marker and reads the server's verdict.
	if err := w.Close(); err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) {
			return notSent, err // the server answered with a refusal
		}
		return unconfirmed, err // no answer: it may or may not have been delivered
	}

	// The server has the message. A failed QUIT doesn't change that.
	_ = c.Quit()
	return accepted, nil
}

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
// one so a failure can be retried by running the program again. Emails whose
// delivery couldn't be confirmed are skipped unless resendUnconfirmed is set.
func sendPending(config *Config, draw *savedDraw, emails []renderedEmail, send sendFunc, resendUnconfirmed bool) error {
	sender, err := mail.ParseAddress(config.SMTP.SenderEmail)
	if err != nil {
		return fmt.Errorf("smtp.sender_email %q is not a valid address: %w", config.SMTP.SenderEmail, err)
	}

	host := net.JoinHostPort(config.SMTP.Host, strconv.Itoa(config.SMTP.Port))
	auth := smtp.PlainAuth("", config.SMTP.UserName, config.SMTP.Password, config.SMTP.Host)

	for i, e := range emails {
		state := &draw.Assignments[i]
		giver := e.Assignment.From.Person.Id
		if state.Sent || (state.Unconfirmed && !resendUnconfirmed) {
			continue
		}

		recipient := e.Assignment.Actor.Person
		msg, envelopeTo, err := buildMessage(sender, recipient, config.SMTP.Subject, e.HTML, time.Now())
		if err != nil {
			return err
		}

		outcome, sendErr := send(host, auth, sender.Address, envelopeTo, msg)
		switch outcome {
		case accepted:
			state.Sent, state.Unconfirmed = true, false
		case unconfirmed:
			state.Unconfirmed = true
		}
		if err := saveDraw(config.AssignmentsFile, draw); err != nil {
			return fmt.Errorf("couldn't save progress after the email for giver %q: %w", giver, err)
		}

		switch outcome {
		case accepted:
			printlnDebug("Sent email to", envelopeTo, "for giver", giver)
		case unconfirmed:
			fmt.Printf("Couldn't confirm the email for giver %q reached the mail server (%v). It won't be sent again automatically.\n", giver, sendErr)
		default:
			return fmt.Errorf("sending email %d of %d (giver %q): %w. %d sent so far; run again to send the rest",
				i+1, len(emails), giver, sendErr, draw.sentCount())
		}
	}

	if ids := draw.unconfirmed(); len(ids) > 0 {
		return fmt.Errorf("%d of %d emails sent. Delivery couldn't be confirmed for givers %s. "+
			"Ask whether their email arrived, then run with -mark-sent %s for those that did, "+
			"or -resend-unconfirmed to send the rest again",
			draw.sentCount(), len(emails), strings.Join(ids, ", "), strings.Join(ids, ","))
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

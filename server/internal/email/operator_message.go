package email

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Operator messages
//
// An operator writes to one customer from the console: by email, as a website
// notification, or both. The words are the operator's, so they are handled as
// untrusted text everywhere: plain text only, cleaned of invisible control
// characters, capped in length, and escaped into the email shell. The website
// shows the same cleaned text, and React escapes it again there.

// Length caps, in characters.
const (
	OperatorSubjectMax = 120
	OperatorMessageMax = 5000
)

// operatorPreheaderMax is the inbox preview length, in characters.
const operatorPreheaderMax = 90

// OperatorMessageError is a validation failure. Its text is shown to the
// operator as it is.
type OperatorMessageError string

func (e OperatorMessageError) Error() string { return string(e) }

// invisibleRune reports the characters dropped from operator text: control
// characters other than a line break or tab, and the direction overrides that
// make text display differently from what it contains (a link or an amount
// that reads as something else). Zero-width joiners stay, because emoji and
// several scripts need them.
func invisibleRune(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
		return true
	case r == '\u200e' || r == '\u200f', // left-to-right / right-to-left marks
		r >= '\u202a' && r <= '\u202e', // embeddings and overrides
		r >= '\u2066' && r <= '\u2069', // isolates
		r == '\ufeff':                  // byte order mark
		return true
	}
	return false
}

// cleanOperatorText normalises line breaks, drops invisible characters, trims
// trailing space from each line and collapses runs of blank lines to one.
func cleanOperatorText(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n\n").Replace(s)
	s = strings.Map(func(r rune) rune {
		if invisibleRune(r) {
			return -1
		}
		if r == '\t' {
			return ' '
		}
		return r
	}, s)

	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, l := range lines {
		l = strings.TrimRightFunc(l, unicode.IsSpace)
		if l == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// CleanOperatorMessage validates and cleans an operator's subject and message.
// The subject becomes a single line, because it is both the email Subject
// header and the notification title. The message keeps its line breaks.
func CleanOperatorMessage(subject, message string) (string, string, error) {
	subject = strings.Join(strings.Fields(cleanOperatorText(subject)), " ")
	message = cleanOperatorText(message)
	switch {
	case subject == "":
		return "", "", OperatorMessageError("Write a subject.")
	case utf8.RuneCountInString(subject) > OperatorSubjectMax:
		return "", "", OperatorMessageError(fmt.Sprintf("Keep the subject to %d characters or fewer.", OperatorSubjectMax))
	case message == "":
		return "", "", OperatorMessageError("Write a message.")
	case utf8.RuneCountInString(message) > OperatorMessageMax:
		return "", "", OperatorMessageError(fmt.Sprintf("Keep the message to %d characters or fewer.", OperatorMessageMax))
	}
	return subject, message, nil
}

// operatorMessageHTML turns cleaned plain text into the email body: escaped,
// with its line breaks kept. No HTML the operator typed survives as markup.
func operatorMessageHTML(message string) string {
	return strings.ReplaceAll(htmlEscape(message), "\n", "<br>")
}

// operatorPreheader is the inbox preview: the start of the message on one line.
func operatorPreheader(message string) string {
	line := strings.Join(strings.Fields(message), " ")
	if utf8.RuneCountInString(line) <= operatorPreheaderMax {
		return line
	}
	r := []rune(line)
	return strings.TrimSpace(string(r[:operatorPreheaderMax-1])) + "…"
}

// operatorMessageTemplate is the email a customer receives. It names their
// account and says what TRIMS never asks for, so a real message is easy to tell
// from a fake one. everyone marks a message sent to all users, and the footer
// says so.
func operatorMessageTemplate(to, subject, message string, everyone bool) mailTemplate {
	sentBy := "Sent by the TRIMS team about your account."
	if everyone {
		sentBy = "Sent by the TRIMS team to everyone with a TRIMS account."
	}
	return mailTemplate{
		Subject:   subject,
		Preheader: operatorPreheader(message),
		Eyebrow:   "Message from TRIMS",
		Headline:  subject,
		Intro:     operatorMessageHTML(message),
		Details:   []Metric{{Label: "Account", Value: to}},
		FooterNote: sentBy + ` We never ask for your password, sign-in codes or card details by email. ` +
			`Questions? Write to <a href="mailto:support@trims.app" style="color:#3F3F46;text-decoration:underline;">support@trims.app</a>.`,
		FooterAccent: true,
	}
}

// SendOperatorMessage emails an operator-written message to one customer.
// subject and message must come from CleanOperatorMessage.
func (s *Sender) SendOperatorMessage(ctx context.Context, to, subject, message string) error {
	t := operatorMessageTemplate(to, subject, message, false)
	return s.Send(ctx, to, t.Subject, renderTransactional(t))
}

// SendOperatorBroadcast emails one recipient of a message sent to all users.
// Each person gets their own email, so no address is shown to anyone else.
// subject and message must come from CleanOperatorMessage.
func (s *Sender) SendOperatorBroadcast(ctx context.Context, to, subject, message string) error {
	t := operatorMessageTemplate(to, subject, message, true)
	return s.Send(ctx, to, t.Subject, renderTransactional(t))
}

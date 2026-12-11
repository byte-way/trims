package email

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"go.uber.org/zap"
)

// Sender sends transactional emails via Brevo (default) or Resend.
//
// Provider selection (EMAIL_PROVIDER: "brevo" | "resend"):
//   - explicit EMAIL_PROVIDER wins;
//   - otherwise Brevo when BREVO_API_KEY is set. A RESEND_API_KEY on its own is
//     never picked up: production sends through Brevo, and Resend is used only
//     when EMAIL_PROVIDER=resend asks for it by name.
type Sender struct {
	provider  string // "resend" | "brevo"
	apiKey    string
	from      string // raw "Name <email>": used by Resend
	fromName  string // parsed: used by Brevo
	fromEmail string // parsed: used by Brevo
	baseURL   string
	client    *http.Client
	logger    *zap.Logger
}

// parseFrom splits "TRIMS <info@trims.app>" into ("TRIMS", "info@trims.app").
// A bare address ("info@trims.app") returns an empty name.
func parseFrom(s string) (name, email string) {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "<"); i >= 0 {
		if j := strings.Index(s, ">"); j > i {
			return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1 : j])
		}
	}
	return "", s
}

// NewSender creates a Sender. It returns nil (no-op) when no provider API key
// is configured so callers can safely nil-check before sending.
func NewSender(logger *zap.Logger) *Sender {
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("EMAIL_PROVIDER")))
	brevoKey := strings.TrimSpace(os.Getenv("BREVO_API_KEY"))
	resendKey := strings.TrimSpace(os.Getenv("RESEND_API_KEY"))

	if provider == "" && brevoKey != "" {
		provider = "brevo"
	}

	from := os.Getenv("EMAIL_FROM")
	if from == "" {
		from = "TRIMS <noreply@trims.app>"
	}
	name, addr := parseFrom(from)
	client := &http.Client{Timeout: 10 * time.Second}

	switch provider {
	case "brevo":
		if brevoKey == "" {
			if logger != nil {
				logger.Warn("EMAIL_PROVIDER=brevo but BREVO_API_KEY not set: email delivery disabled")
			}
			return nil
		}
		if logger != nil {
			logger.Info("email delivery via brevo", zap.String("from", addr))
		}
		return &Sender{
			provider: "brevo", apiKey: brevoKey, from: from, fromName: name, fromEmail: addr,
			baseURL: "https://api.brevo.com/v3/smtp/email", client: client, logger: logger,
		}
	case "resend":
		if resendKey == "" {
			if logger != nil {
				logger.Warn("EMAIL_PROVIDER=resend but RESEND_API_KEY not set: email delivery disabled")
			}
			return nil
		}
		return &Sender{
			provider: "resend", apiKey: resendKey, from: from, fromName: name, fromEmail: addr,
			baseURL: "https://api.resend.com", client: client, logger: logger,
		}
	default:
		if logger != nil {
			logger.Warn("no email provider configured (set BREVO_API_KEY): email delivery disabled")
		}
		return nil
	}
}

// Resend request shape
type sendRequest struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	HTML    string   `json:"html"`
}

// Brevo request shape
type brevoAddress struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}
type brevoSendRequest struct {
	Sender      brevoAddress   `json:"sender"`
	To          []brevoAddress `json:"to"`
	Subject     string         `json:"subject"`
	HTMLContent string         `json:"htmlContent"`
}

// headerText makes a value safe for a single-line mail header. Subjects carry
// user-controlled text (workspace and inviter names, workflow subjects), and a
// CR or LF in a header value is the classic header-injection vector: a new
// line can start a Bcc: or a second body. The providers take JSON, but what
// they do with a raw newline is theirs to decide, so it never reaches them.
func headerText(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r < 0x20 || r == 0x7f || r == '\u2028' || r == '\u2029'
	}), " ")
}

// validRecipient accepts exactly one bare address. A comma, semicolon, angle
// bracket, whitespace or control character could turn one recipient into
// several (or into a display-name phrase) depending on how the provider splits
// the string.
func validRecipient(to string) bool {
	if to == "" || len(to) > 320 || strings.Count(to, "@") != 1 {
		return false
	}
	for _, r := range to {
		if r <= 0x20 || r == 0x7f || strings.ContainsRune(",;<>\"()[]\\", r) {
			return false
		}
	}
	at := strings.IndexByte(to, '@')
	return at > 0 && at < len(to)-1
}

// Send dispatches a single transactional email via the configured provider.
func (s *Sender) Send(ctx context.Context, to, subject, html string) error {
	if s == nil {
		return fmt.Errorf("email sender not configured")
	}
	if !validRecipient(to) {
		return fmt.Errorf("invalid recipient address")
	}
	subject = headerText(subject)
	if s.provider == "brevo" {
		return s.sendBrevo(ctx, to, subject, html)
	}
	return s.sendResend(ctx, to, subject, html)
}

func (s *Sender) sendResend(ctx context.Context, to, subject, html string) error {
	payload := sendRequest{From: s.from, To: []string{to}, Subject: subject, HTML: html}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal email: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.baseURL+"/emails", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.apiKey)
	req.Header.Set("Content-Type", "application/json")
	return s.do(req, "resend")
}

func (s *Sender) sendBrevo(ctx context.Context, to, subject, html string) error {
	payload := brevoSendRequest{
		Sender:      brevoAddress{Name: s.fromName, Email: s.fromEmail},
		To:          []brevoAddress{{Email: to}},
		Subject:     subject,
		HTMLContent: html,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal email: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.baseURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("api-key", s.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return s.do(req, "brevo")
}

// do executes the request and surfaces the provider's error body on failure so
// callers can see why it was rejected (unverified sender, quota, etc.).
func (s *Sender) do(req *http.Request, provider string) error {
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("send email: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return fmt.Errorf("%s API error: status %d: %s", provider, resp.StatusCode, strings.TrimSpace(buf.String()))
	}
	return nil
}

// Transactional email template
//
// One shared, well-tested HTML shell used by every transactional email so the
// brand shows up consistently. Design goals:
//
//   * Inbox-safe: table-based layout, inline styles, VML bulletproof button
//     for Outlook. Renders cleanly in Gmail, Apple Mail, Outlook, and mobile.
//   * Modern SaaS look: logo above a white card on a soft grey page, brand ink
//     accent, an eyebrow label, a details panel (account, expiry) and a footer
//     with help, privacy and terms links.
//   * Copy-paste fallback: the destination URL is shown under the button as a
//     selectable code line, in case the button gets stripped or blocked.
//   * Preheader text: hidden preview line shown in the inbox list before the
//     user opens the email: usually the difference between a click and a skip.

// Metric is a single labelled stat rendered in an email metric grid, or one
// label/value row in a template's Details panel.
type Metric struct{ Label, Value string }

// Shared type stacks for every email. System fonts only: web fonts load in a
// handful of clients and add a third-party request to every open.
const (
	mailFont = `system-ui,-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,'Helvetica Neue',Arial,sans-serif`
	mailMono = `'SFMono-Regular',Menlo,Consolas,'Liberation Mono',monospace`
)

type mailTemplate struct {
	Subject      string   // used verbatim as the Subject header
	Preheader    string   // hidden inbox preview (recommended 40-90 chars)
	Eyebrow      string   // optional small label above the headline, e.g. "Sign-in request"
	Headline     string   // large H1 at the top of the card
	Intro        string   // main paragraph (safe HTML allowed, e.g. <strong>)
	ContentBlock string   // optional raw-HTML block rendered under the intro (e.g. a metric grid)
	Details      []Metric // optional label/value rows (account, expiry); plain text, escaped
	ButtonText   string   // CTA label
	ButtonURL    string   // CTA target
	FooterNote   string   // small print at the bottom of the card (safe HTML allowed)
	// FooterAccent turns the small print into a quiet callout with an ink edge:
	// used by security-sensitive emails (sign-in link, password reset, 2FA disable).
	FooterAccent bool
}

// Template is the exported form of mailTemplate, for callers outside this package.
//
// An alias rather than a rename: mailTemplate is referenced by all nine Send* methods
// below, and every field on it is already exported, so an alias makes the type usable
// from other packages without touching those call sites.
type Template = mailTemplate

// RenderTransactional renders the shared email shell.
//
// Exported so internal/workflows can stop maintaining its own bare-<div> template. That
// one had no logo, no card and no footer, which made workflow mail the only email in the
// product that did not look like the product.
//
// Intro and ContentBlock are raw HTML by design; callers are responsible for escaping
// anything user-authored. workflowEmailHTML does exactly that.
func RenderTransactional(t Template) string { return renderTransactional(t) }

func renderTransactional(t mailTemplate) string {
	// Inbox preview line. The run of invisible characters after it stops Gmail and
	// Apple Mail from padding the preview with the first lines of the body.
	preheader := htmlEscape(t.Preheader) + strings.Repeat("&#847;&zwnj;&nbsp;", 40)

	// Brand logo mark: three descending "shorten" bars, hand-built in table/div HTML
	// so it renders in Gmail/Apple/Outlook without an external image (email clients
	// block SVG and often data-URIs).
	//
	// It matches the real mark (web/src/components/brand/logo.tsx,
	// web/public/icon.svg): all three bars in one solid colour, with the descent
	// shown purely through width. Widths track the mark's 36 / 24 / 13 ratio on a 48
	// grid, scaled to 30 / 20 / 11 px. The colour is --brand (#09090B), not
	// --text-100 (#141414): the mark is the brand ink, and the body text colour
	// would make the logo a shade lighter than the app's.
	logo := `
      <table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>
        <td style="vertical-align:middle;padding-right:13px;">
          <div style="width:30px;height:5px;background-color:#09090B;border-radius:3px;font-size:0;line-height:5px;">&nbsp;</div>
          <div style="width:20px;height:5px;background-color:#09090B;border-radius:3px;margin-top:4px;font-size:0;line-height:5px;">&nbsp;</div>
          <div style="width:11px;height:5px;background-color:#09090B;border-radius:3px;margin-top:4px;font-size:0;line-height:5px;">&nbsp;</div>
        </td>
        <td style="font-family:system-ui,-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;font-size:17px;font-weight:700;letter-spacing:0.16em;color:#09090B;vertical-align:middle;">TRIMS</td>
      </tr></table>`

	// Optional small label above the headline ("Sign-in request").
	eyebrow := ""
	if e := strings.TrimSpace(t.Eyebrow); e != "" {
		eyebrow = fmt.Sprintf(`<p style="margin:0 0 10px 0;font-family:%s;font-size:12px;line-height:1.4;font-weight:600;letter-spacing:0.08em;text-transform:uppercase;color:#71717A;">%s</p>`,
			mailFont, htmlEscape(e))
	}

	// Under the intro, in this order: the raw-HTML block (a metric grid, a one-time
	// code), then the plain-text details panel (account, expiry).
	contentRow := ""
	if strings.TrimSpace(t.ContentBlock) != "" {
		contentRow = fmt.Sprintf(`<tr><td class="px" style="padding:22px 40px 0 40px;">%s</td></tr>`, t.ContentBlock)
	}
	detailsRow := ""
	if d := renderDetails(t.Details); d != "" {
		detailsRow = fmt.Sprintf(`<tr><td class="px" style="padding:22px 40px 0 40px;">%s</td></tr>`, d)
	}

	// Bulletproof CTA button + fallback URL, only when the template has a link.
	// Code-only emails (e.g. account-deletion confirmation) omit both. The VML
	// roundrect is Outlook's button; every other client gets the <a>, which turns
	// full-width on a phone.
	ctaBlock := ""
	if strings.TrimSpace(t.ButtonURL) != "" {
		ctaBlock = fmt.Sprintf(`
            <tr><td class="px" align="center" style="padding:28px 40px 0 40px;">
              <table role="presentation" cellpadding="0" cellspacing="0" border="0" align="center" class="btn" style="margin:0 auto;">
                <tr><td align="center">
                  <!--[if mso]>
                  <v:roundrect xmlns:v="urn:schemas-microsoft-com:vml" xmlns:w="urn:schemas-microsoft-com:office:word"
                    href="%[1]s" style="height:48px;v-text-anchor:middle;width:260px;" arcsize="21%%" strokecolor="#09090B" fillcolor="#09090B">
                    <w:anchorlock/>
                    <center style="color:#FFFFFF;font-family:Arial,sans-serif;font-size:15px;font-weight:600;">%[2]s</center>
                  </v:roundrect>
                  <![endif]-->
                  <!--[if !mso]><!-->
                  <a href="%[1]s" target="_blank" class="btn-a"
                     style="display:inline-block;min-width:220px;padding:0 28px;background-color:#09090B;color:#FFFFFF;font-family:%[3]s;font-size:15px;font-weight:600;line-height:48px;text-align:center;text-decoration:none;border-radius:10px;-webkit-text-size-adjust:none;mso-hide:all;">%[2]s</a>
                  <!--<![endif]-->
                </td></tr>
              </table>
            </td></tr>
            <tr><td class="px" style="padding:20px 40px 0 40px;">
              <p style="margin:0 0 6px 0;font-family:%[3]s;font-size:12px;line-height:1.5;color:#71717A;">Button not working? Copy this link into your browser:</p>
              <p style="margin:0;font-family:%[4]s;font-size:12px;line-height:1.55;color:#3F3F46;word-break:break-all;background-color:#F7F7F8;border:1px solid #E9E9EC;border-radius:10px;padding:10px 12px;">%[1]s</p>
            </td></tr>`, htmlEscape(t.ButtonURL), htmlEscape(t.ButtonText), mailFont, mailMono)
	}

	// Small print, under a hairline. Security-sensitive mail gets a quiet callout
	// with an ink edge, so "didn't request this?" is read rather than skimmed past.
	footerRow := `<tr><td style="padding:0 0 36px 0;font-size:0;line-height:0;">&nbsp;</td></tr>`
	if strings.TrimSpace(t.FooterNote) != "" {
		note := fmt.Sprintf(`<p style="margin:0;font-family:%s;font-size:13px;line-height:1.6;color:#71717A;">%s</p>`, mailFont, t.FooterNote)
		if t.FooterAccent {
			note = fmt.Sprintf(`<table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" style="background-color:#F7F7F8;border:1px solid #E9E9EC;border-left:3px solid #09090B;border-radius:10px;"><tr><td style="padding:12px 16px;font-family:%s;font-size:13px;line-height:1.6;color:#3F3F46;">%s</td></tr></table>`,
				mailFont, t.FooterNote)
		}
		footerRow = fmt.Sprintf(`
            <tr><td class="px" style="padding:28px 40px 0 40px;"><div style="height:1px;background-color:#EDEDF0;font-size:0;line-height:1px;">&nbsp;</div></td></tr>
            <tr><td class="px" style="padding:20px 40px 36px 40px;">%s</td></tr>`, note)
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en" xmlns="http://www.w3.org/1999/xhtml" xmlns:v="urn:schemas-microsoft-com:vml" xmlns:o="urn:schemas-microsoft-com:office:office">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <meta name="x-apple-disable-message-reformatting">
  <meta name="format-detection" content="telephone=no,date=no,address=no,email=no,url=no">
  <meta name="color-scheme" content="light">
  <meta name="supported-color-schemes" content="light">
  <title>%[1]s</title>
  <!--[if mso]><style>* { font-family: Arial, sans-serif !important; }</style><![endif]-->
  <style>
    @media only screen and (max-width:600px) {
      .card  { border-radius:0 !important; border-left:0 !important; border-right:0 !important; }
      .px    { padding-left:24px !important; padding-right:24px !important; }
      .h1    { font-size:22px !important; }
      .btn   { width:100%% !important; }
      .btn-a { display:block !important; min-width:0 !important; }
    }
  </style>
</head>
<body style="margin:0;padding:0;background-color:#F4F4F5;-webkit-font-smoothing:antialiased;">
  <div style="display:none;font-size:1px;line-height:1px;max-height:0;max-width:0;opacity:0;overflow:hidden;visibility:hidden;mso-hide:all;">%[2]s</div>
  <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" style="background-color:#F4F4F5;">
    <tr><td align="center" style="padding:40px 12px 32px 12px;">
      <table role="presentation" width="560" cellpadding="0" cellspacing="0" border="0" style="max-width:560px;width:100%%;">
        <!-- Logo -->
        <tr><td class="px" style="padding:0 8px 20px 8px;">%[3]s</td></tr>
        <!-- Card -->
        <tr><td>
          <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" class="card"
                 style="background-color:#FFFFFF;border:1px solid #E4E4E7;border-radius:16px;">
            <tr><td class="px" style="padding:36px 40px 0 40px;">
              %[4]s
              <h1 class="h1" style="margin:0 0 12px 0;font-family:%[10]s;font-size:24px;line-height:1.3;font-weight:700;letter-spacing:-0.01em;color:#09090B;">%[5]s</h1>
              <p style="margin:0;font-family:%[10]s;font-size:15px;line-height:1.65;color:#3F3F46;">%[6]s</p>
            </td></tr>
            <!-- Optional content block (metric grid, one-time code) -->
            %[7]s
            <!-- Optional details panel (account, expiry) -->
            %[8]s
            <!-- CTA + fallback (only when the template has a link) -->
            %[9]s
            <!-- Small print -->
            %[11]s
          </table>
        </td></tr>
        <!-- Brand footer -->
        <tr><td align="center" style="padding:26px 16px 0 16px;">
          <p style="margin:0 0 8px 0;font-family:%[10]s;font-size:12px;line-height:1.5;color:#52525B;"><strong style="color:#18181B;letter-spacing:0.08em;">TRIMS</strong> &nbsp;&middot;&nbsp; Shorten links, amplify reach</p>
          <p style="margin:0 0 10px 0;font-family:%[10]s;font-size:12px;line-height:1.5;color:#52525B;">
            <a href="https://trims.app/help" target="_blank" style="color:#52525B;text-decoration:underline;">Help center</a> &nbsp;&middot;&nbsp;
            <a href="https://trims.app/privacy" target="_blank" style="color:#52525B;text-decoration:underline;">Privacy</a> &nbsp;&middot;&nbsp;
            <a href="https://trims.app/terms" target="_blank" style="color:#52525B;text-decoration:underline;">Terms</a>
          </p>
          <p style="margin:0;font-family:%[10]s;font-size:11px;line-height:1.6;color:#71717A;">This is a service email from TRIMS.<br>&copy; %[12]d TRIMS. All rights reserved.</p>
        </td></tr>
      </table>
    </td></tr>
  </table>
</body>
</html>`,
		htmlEscape(t.Subject),  // 1
		preheader,              // 2
		logo,                   // 3
		eyebrow,                // 4
		htmlEscape(t.Headline), // 5
		t.Intro,                // 6
		contentRow,             // 7
		detailsRow,             // 8
		ctaBlock,               // 9
		mailFont,               // 10
		footerRow,              // 11
		time.Now().Year(),      // 12
	)
}

// renderDetails lays out label/value rows in a quiet panel: "Account · you@x.com",
// "Link expires · In 15 minutes". Both halves are plain text and escaped here.
func renderDetails(rows []Metric) string {
	if len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background-color:#F7F7F8;border:1px solid #E9E9EC;border-radius:12px;">`)
	for i, r := range rows {
		edge := ""
		if i > 0 {
			edge = "border-top:1px solid #E9E9EC;"
		}
		fmt.Fprintf(&b, `<tr><td style="padding:11px 16px;%[1]sfont-family:%[2]s;font-size:13px;line-height:1.45;color:#71717A;width:40%%;vertical-align:top;">%[3]s</td>`+
			`<td style="padding:11px 16px;%[1]sfont-family:%[2]s;font-size:13px;line-height:1.45;color:#18181B;font-weight:600;text-align:right;word-break:break-word;vertical-align:top;">%[4]s</td></tr>`,
			edge, mailFont, htmlEscape(r.Label), htmlEscape(r.Value))
	}
	b.WriteString(`</table>`)
	return b.String()
}

// renderMetricGrid lays out labelled stats as email-safe 2-up cards: recessed grey cards
// on the white card. Falls back to a single full-width card for an odd count.
func renderMetricGrid(metrics []Metric) string {
	if len(metrics) == 0 {
		return ""
	}
	card := func(m Metric) string {
		return fmt.Sprintf(`
            <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" style="background-color:#F1F3F6;border:1px solid #E5E5E5;border-radius:12px;">
              <tr><td style="padding:15px 18px;">
                <div style="font-family:system-ui,-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;font-size:11px;font-weight:600;letter-spacing:0.07em;text-transform:uppercase;color:#4A4A4A;">%s</div>
                <div style="font-family:system-ui,-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;font-size:26px;font-weight:700;color:#141414;line-height:1.15;margin-top:6px;">%s</div>
              </td></tr>
            </table>`, htmlEscape(m.Label), htmlEscape(m.Value))
	}
	var rows []string
	for i := 0; i < len(metrics); i += 2 {
		left := fmt.Sprintf(`<td width="50%%" valign="top" style="padding:5px;">%s</td>`, card(metrics[i]))
		right := `<td width="50%" style="padding:5px;">&nbsp;</td>`
		if i+1 < len(metrics) {
			right = fmt.Sprintf(`<td width="50%%" valign="top" style="padding:5px;">%s</td>`, card(metrics[i+1]))
		}
		rows = append(rows, "<tr>"+left+right+"</tr>")
	}
	return `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:0 -5px;">` + strings.Join(rows, "") + `</table>`
}

// htmlEscape is a tiny escaper for values that go into text nodes / attributes.
// We only escape the values that we control (subject/preheader/headline/URL);
// intro and footerNote may contain intentional HTML (e.g. <strong>).
func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(s)
}

// SendAccountDeletionCode emails a short one-time code that confirms an account
// deletion request. The code (not a link) is entered back in the app.
func (s *Sender) SendAccountDeletionCode(ctx context.Context, to, code string) error {
	intro := `You asked to permanently delete your TRIMS account. To confirm, enter this code in the app.<br><br>` +
		`Deleting your account also deletes <strong style="color:#18181B;">every workspace you own, for all of its members</strong>, including their links, and cancels those workspaces' paid subscriptions immediately. Workspaces you only belong to are not affected; you are just removed from them.`
	codeBlock := fmt.Sprintf(
		`<table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0"><tr><td align="center">`+
			`<span style="display:inline-block;font-family:%s;font-size:30px;font-weight:700;letter-spacing:0.32em;color:#09090B;background-color:#F7F7F8;border:1px solid #E4E4E7;border-radius:12px;padding:16px 18px 16px 28px;">%s</span>`+
			`</td></tr></table>`,
		mailMono, htmlEscape(code))
	html := renderTransactional(mailTemplate{
		Subject:      "Confirm your TRIMS account deletion",
		Preheader:    "Your account-deletion confirmation code. It expires in 15 minutes.",
		Eyebrow:      "Account deletion",
		Headline:     "Confirm account deletion",
		Intro:        intro,
		ContentBlock: codeBlock,
		Details:      []Metric{{Label: "Account", Value: to}, {Label: "Code expires", Value: "In 15 minutes"}},
		FooterNote:   `<strong style="color:#18181B;">Didn't request this?</strong> Don't enter the code, and consider changing your password. Your account stays safe as long as the code isn't used.`,
		FooterAccent: true,
	})
	return s.Send(ctx, to, "Confirm your TRIMS account deletion", html)
}

// verificationTemplate is the sign-up email: confirm the address to activate the account.
func verificationTemplate(to, verifyURL string) mailTemplate {
	return mailTemplate{
		Subject:   "Verify your TRIMS email",
		Preheader: "Confirm your email address to finish setting up your TRIMS account.",
		Eyebrow:   "Welcome to TRIMS",
		Headline:  "Confirm your email address",
		Intro: fmt.Sprintf(`Thanks for signing up. Confirm that <strong style="color:#18181B;">%s</strong> is your email address to activate your account and start creating short links.`,
			htmlEscape(to)),
		Details:    []Metric{{Label: "Link expires", Value: "In 24 hours"}},
		ButtonText: "Confirm email address",
		ButtonURL:  verifyURL,
		FooterNote: "If you didn't create a TRIMS account, you can safely ignore this email.",
	}
}

// SendEmailVerification sends a "confirm your email" link to a new sign-up.
func (s *Sender) SendEmailVerification(ctx context.Context, to, verifyURL string) error {
	t := verificationTemplate(to, verifyURL)
	return s.Send(ctx, to, t.Subject, renderTransactional(t))
}

// passwordResetTemplate is the "choose a new password" email.
func passwordResetTemplate(to, resetURL string) mailTemplate {
	return mailTemplate{
		Subject:   "Reset your TRIMS password",
		Preheader: "Choose a new password. The link expires in 1 hour.",
		Eyebrow:   "Password reset",
		Headline:  "Reset your password",
		Intro: fmt.Sprintf(`We received a request to reset the password for <strong style="color:#18181B;">%s</strong>. Use the button below to choose a new one.`,
			htmlEscape(to)),
		Details:      []Metric{{Label: "Link expires", Value: "In 1 hour"}, {Label: "Use", Value: "One time only"}},
		ButtonText:   "Choose a new password",
		ButtonURL:    resetURL,
		FooterNote:   `<strong style="color:#18181B;">Didn't ask for this?</strong> Ignore this email. Your password won't change unless you open the link and set a new one.`,
		FooterAccent: true,
	}
}

// SendPasswordReset sends a password reset email with the provided URL.
func (s *Sender) SendPasswordReset(ctx context.Context, to, resetURL string) error {
	t := passwordResetTemplate(to, resetURL)
	return s.Send(ctx, to, t.Subject, renderTransactional(t))
}

// magicLinkTemplate is the passwordless sign-in email.
func magicLinkTemplate(to, magicURL string) mailTemplate {
	return mailTemplate{
		Subject:   "Your TRIMS sign-in link",
		Preheader: "Sign in to TRIMS with one tap. The link expires in 15 minutes.",
		Eyebrow:   "Sign-in request",
		Headline:  "Sign in to TRIMS",
		Intro: fmt.Sprintf(`Use the button below to sign in as <strong style="color:#18181B;">%s</strong>. No password needed.`,
			htmlEscape(to)),
		Details:      []Metric{{Label: "Link expires", Value: "In 15 minutes"}, {Label: "Use", Value: "One time only"}},
		ButtonText:   "Sign in to TRIMS",
		ButtonURL:    magicURL,
		FooterNote:   `<strong style="color:#18181B;">Didn't request this?</strong> You can ignore this email; nothing changes on your account. This link signs you in without a password, so never forward or share it.`,
		FooterAccent: true,
	}
}

// SendMagicLink sends a magic sign-in link email.
func (s *Sender) SendMagicLink(ctx context.Context, to, magicURL string) error {
	t := magicLinkTemplate(to, magicURL)
	return s.Send(ctx, to, t.Subject, renderTransactional(t))
}

// googlePasswordResetTemplate answers a password-reset request for an account
// that signs in with Google. Such an account has no TRIMS password, and none can
// be added, so instead of a reset link it gets a pointer back to Google sign-in.
// The request page says the same thing for every address, so this email is the
// only place that tells the account's owner which it is.
func googlePasswordResetTemplate(to, signInURL string) mailTemplate {
	return mailTemplate{
		Subject:   "You sign in to TRIMS with Google",
		Preheader: "This account has no TRIMS password. Sign in with Google instead.",
		Eyebrow:   "Password reset",
		Headline:  "Your account uses Google sign-in",
		Intro: fmt.Sprintf(`Someone asked to reset the password for <strong style="color:#18181B;">%s</strong>. This account signs in with Google, so it has no TRIMS password to reset. Sign in with the same Google account you used before.`,
			htmlEscape(to)),
		ButtonText:   "Sign in with Google",
		ButtonURL:    signInURL,
		FooterNote:   `<strong style="color:#18181B;">Didn't ask for this?</strong> You can ignore this email. Nothing on your account changed.`,
		FooterAccent: true,
	}
}

// SendGooglePasswordReset tells a Google sign-in account that it has no
// password to reset (see googlePasswordResetTemplate).
func (s *Sender) SendGooglePasswordReset(ctx context.Context, to, signInURL string) error {
	t := googlePasswordResetTemplate(to, signInURL)
	return s.Send(ctx, to, t.Subject, renderTransactional(t))
}

// Send2FADisable emails a one-time link that lets the recipient disable 2FA
// on their account when they've lost access to their authenticator app and
// recovery codes. Trust anchor is email possession: the same as password
// reset. The link expires in 30 minutes and single-uses.
func (s *Sender) Send2FADisable(ctx context.Context, to, disableURL string) error {
	html := renderTransactional(mailTemplate{
		Subject:      "Disable 2FA on your TRIMS account",
		Preheader:    "Confirm to remove two-factor authentication. The link expires in 30 minutes.",
		Eyebrow:      "Security",
		Headline:     "Turn off two-factor authentication",
		Intro:        `You asked to remove two-factor authentication (2FA) from your TRIMS account. Confirm with the button below.`,
		Details:      []Metric{{Label: "Account", Value: to}, {Label: "Link expires", Value: "In 30 minutes"}, {Label: "Use", Value: "One time only"}},
		ButtonText:   "Turn off 2FA",
		ButtonURL:    disableURL,
		FooterNote:   `<strong style="color:#18181B;">Didn't request this?</strong> Ignore this email. Your 2FA stays on, and nobody can act on this link without opening it from your inbox.`,
		FooterAccent: true,
	})
	return s.Send(ctx, to, "Disable 2FA on your TRIMS account", html)
}

// RoleLabel turns a stored workspace role ("editor") into the label customers
// see elsewhere in the product ("Editor"). Unknown roles are title-cased.
func RoleLabel(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "owner":
		return "Owner"
	case "admin":
		return "Admin"
	case "editor":
		return "Editor"
	case "viewer":
		return "Viewer"
	case "client":
		return "Client"
	case "":
		return "Member"
	}
	r := strings.TrimSpace(role)
	return strings.ToUpper(r[:1]) + r[1:]
}

// SendTeamInvite sends a workspace invitation email.
func (s *Sender) SendTeamInvite(ctx context.Context, to, inviterName, workspaceName, inviteURL, role string) error {
	role = RoleLabel(role)
	safeInviter := htmlEscape(inviterName)
	safeWorkspace := htmlEscape(workspaceName)
	safeRole := htmlEscape(role)
	intro := fmt.Sprintf(`<strong style="color:#18181B;">%s</strong> invited you to join <strong style="color:#18181B;">%s</strong> on TRIMS as <strong style="color:#18181B;">%s</strong>.`,
		safeInviter, safeWorkspace, safeRole)
	subject := fmt.Sprintf("%s invited you to %s on TRIMS", inviterName, workspaceName)
	html := renderTransactional(mailTemplate{
		Subject:    subject,
		Preheader:  fmt.Sprintf("Join %s on TRIMS as %s", workspaceName, role),
		Eyebrow:    "Team invitation",
		Headline:   "You've been invited",
		Intro:      intro,
		Details:    []Metric{{Label: "Workspace", Value: workspaceName}, {Label: "Your role", Value: role}, {Label: "Invitation expires", Value: "In 48 hours"}},
		ButtonText: "Accept invitation",
		ButtonURL:  inviteURL,
		FooterNote: "If you weren't expecting this invitation, you can safely ignore this email.",
	})
	return s.Send(ctx, to, subject, html)
}

// SendReportWithUnsubscribe is SendReport with a one-click unsubscribe link in
// the footer (GET <unsubscribeURL> removes this recipient from the report).
func (s *Sender) SendReportWithUnsubscribe(ctx context.Context, to, reportName, rangeLabel string, metrics []Metric, openURL, unsubscribeURL string) error {
	footer := "You're receiving this because this report was scheduled or emailed to you from TRIMS."
	if u := strings.TrimSpace(unsubscribeURL); u != "" {
		footer += ` <a href="` + htmlEscape(u) + `" style="color:#6b6b6b;text-decoration:underline;">Unsubscribe from this report</a>.`
	}
	subject := "Your TRIMS report: " + reportName
	intro := fmt.Sprintf(
		`<strong style="color:#141414;">%s</strong>&nbsp;&middot;&nbsp;%s`,
		htmlEscape(reportName), htmlEscape(rangeLabel))
	html := renderTransactional(mailTemplate{
		Subject:      subject,
		Preheader:    fmt.Sprintf("%s. Your analytics summary is ready", rangeLabel),
		Eyebrow:      "Analytics report",
		Headline:     "Your analytics report",
		Intro:        intro,
		ContentBlock: renderMetricGrid(metrics),
		ButtonText:   "Open full report",
		ButtonURL:    openURL,
		FooterNote:   footer,
	})
	return s.Send(ctx, to, subject, html)
}

// SendSecurityAlert emails a plain security notification (no CTA) to the
// configured operator/security address, e.g. "a new operator was created" or
// "an account was impersonated". Uses the FooterAccent (red) tone.
func (s *Sender) SendSecurityAlert(ctx context.Context, to, subject, headline, bodyHTML string) error {
	html := renderTransactional(mailTemplate{
		Subject:      subject,
		Preheader:    headline,
		Eyebrow:      "Security alert",
		Headline:     headline,
		Intro:        bodyHTML,
		FooterNote:   "This is an automated security alert from the TRIMS operator console. If this wasn't expected, review the admin audit log immediately.",
		FooterAccent: true,
	})
	return s.Send(ctx, to, subject, html)
}

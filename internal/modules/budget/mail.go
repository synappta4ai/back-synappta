package budget

import (
	"crypto/tls"
	"fmt"
	"log"
	"net/smtp"
	"strings"
)

// Mailer sends mail through the global SMTP configured in docker-compose.
type Mailer struct {
	Host     string
	Port     string
	User     string
	Password string
	From     string
	UseTLS   bool
}

// Send sends a plain-text mail. Empty host disables sending (logged only).
func (m *Mailer) Send(to, subject, body string) error {
	if m == nil || strings.TrimSpace(m.Host) == "" || strings.TrimSpace(to) == "" {
		log.Printf("[budget] smtp not configured or empty recipient; mail skipped: to=%q subject=%q", to, subject)
		return nil
	}
	from := m.From
	if from == "" {
		from = m.User
	}
	if from == "" {
		from = "no-reply@synapta.local"
	}
	addr := m.Host + ":" + m.Port
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n",
		from, to, subject, body)
	var auth smtp.Auth
	if m.User != "" {
		auth = smtp.PlainAuth("", m.User, m.Password, m.Host)
	}
	if !m.UseTLS {
		return smtp.SendMail(addr, auth, from, []string{to}, []byte(msg))
	}
	c, err := smtp.Dial(addr)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.StartTLS(&tls.Config{ServerName: m.Host}); err != nil {
		return err
	}
	if auth != nil {
		if err := c.Auth(auth); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

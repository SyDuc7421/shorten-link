package mail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
)

type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
}

type SMTPMailer struct {
	cfg SMTPConfig
	log *zap.Logger

	dialAddr string
	rootCAs  *x509.CertPool
}

func NewSMTPMailer(cfg SMTPConfig, log *zap.Logger) *SMTPMailer {
	return &SMTPMailer{cfg: cfg, log: log}
}

func (m *SMTPMailer) SendPasswordReset(ctx context.Context, to, link string) error {
	msg, err := passwordResetMessage(m.cfg.From, to, link)
	if err == nil {
		err = m.send(ctx, to, msg)
	}
	if err != nil {
		m.log.Warn("send password reset mail", zap.String("to", to), zap.Error(err))
	}
	return err
}

func (m *SMTPMailer) SendPasswordChanged(ctx context.Context, to string, changedAt time.Time, forgotURL string) error {
	msg, err := passwordChangedMessage(m.cfg.From, to, changedAt, forgotURL)
	if err == nil {
		err = m.send(ctx, to, msg)
	}
	if err != nil {
		m.log.Warn("send password changed mail", zap.String("to", to), zap.Error(err))
	}
	return err
}

func (m *SMTPMailer) send(ctx context.Context, to string, msg []byte) error {
	addr := net.JoinHostPort(m.cfg.Host, strconv.Itoa(m.cfg.Port))
	if m.dialAddr != "" {
		addr = m.dialAddr
	}
	tlsConfig := &tls.Config{ServerName: m.cfg.Host, MinVersion: tls.VersionTLS12, RootCAs: m.rootCAs}

	// Port 465 speaks TLS from the first byte ("implicit TLS"); reading a
	// plain-text greeting there would hang until the deadline.
	implicitTLS := m.cfg.Port == 465
	var d net.Dialer
	var conn net.Conn
	var err error
	if implicitTLS {
		conn, err = (&tls.Dialer{NetDialer: &d, Config: tlsConfig}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("mail: dial %s: %w", addr, err)
	}
	// net/smtp has no context support; the deadline bounds the whole exchange.
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			conn.Close()
			return fmt.Errorf("mail: set deadline: %w", err)
		}
	}

	c, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("mail: smtp handshake: %w", err)
	}
	defer c.Close()

	if !implicitTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsConfig); err != nil {
				return fmt.Errorf("mail: starttls: %w", err)
			}
		} else if !isLoopback(m.cfg.Host) {
			return fmt.Errorf("mail: %s does not offer STARTTLS; refusing to send in clear text", m.cfg.Host)
		}
	}
	if m.cfg.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)); err != nil {
			return fmt.Errorf("mail: auth: %w", err)
		}
	}
	if err := c.Mail(m.cfg.From); err != nil {
		return fmt.Errorf("mail: MAIL FROM: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("mail: RCPT TO: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("mail: write body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: end body: %w", err)
	}
	return c.Quit()
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type LogMailer struct {
	log *zap.Logger
}

func NewLogMailer(log *zap.Logger) *LogMailer {
	return &LogMailer{log: log}
}

func (m *LogMailer) SendPasswordReset(_ context.Context, to, link string) error {
	m.log.Info("password reset link (SMTP_HOST not set, mail not sent)",
		zap.String("to", to), zap.String("link", link))
	return nil
}

func (m *LogMailer) SendPasswordChanged(_ context.Context, to string, _ time.Time, _ string) error {
	m.log.Info("password changed notice (SMTP_HOST not set, mail not sent)", zap.String("to", to))
	return nil
}

// checkAddresses rejects anything but a bare address; this includes CR/LF,
// which would inject headers.
func checkAddresses(addrs ...string) error {
	for _, a := range addrs {
		parsed, err := mail.ParseAddress(a)
		if err != nil || parsed.Address != a {
			return fmt.Errorf("mail: invalid address %q", a)
		}
	}
	return nil
}

func passwordResetMessage(from, to, link string) ([]byte, error) {
	if err := checkAddresses(from, to); err != nil {
		return nil, err
	}

	var b strings.Builder
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("From", from)
	header("To", to)
	header("Subject", "Reset your password")
	header("Date", time.Now().UTC().Format(time.RFC1123Z))
	header("MIME-Version", "1.0")
	header("Content-Type", "text/plain; charset=UTF-8")
	b.WriteString("\r\n")
	b.WriteString("Someone asked to reset the password for this account.\r\n\r\n")
	b.WriteString("Open this link to choose a new password:\r\n")
	b.WriteString(link + "\r\n\r\n")
	b.WriteString("This link expires in 30 minutes and works once.\r\n")
	b.WriteString("If you did not ask for it, ignore this email. Your password has not changed.\r\n")
	return []byte(b.String()), nil
}

func passwordChangedMessage(from, to string, changedAt time.Time, forgotURL string) ([]byte, error) {
	if err := checkAddresses(from, to); err != nil {
		return nil, err
	}

	var b strings.Builder
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("From", from)
	header("To", to)
	header("Subject", "Your password was changed")
	header("Date", time.Now().UTC().Format(time.RFC1123Z))
	header("MIME-Version", "1.0")
	header("Content-Type", "text/plain; charset=UTF-8")
	b.WriteString("\r\n")
	b.WriteString("The password for this account was changed on " + changedAt.UTC().Format(time.RFC1123) + ".\r\n\r\n")
	b.WriteString("If this was not you, reset your password now:\r\n")
	b.WriteString(forgotURL + "\r\n")
	return []byte(b.String()), nil
}

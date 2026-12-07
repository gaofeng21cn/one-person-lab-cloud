package identity

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// NotificationEmailMailer sends short-lived OTP verification codes for
// binding an account's notification email.
type NotificationEmailMailer interface {
	SendVerificationCode(ctx context.Context, toEmail, code string, ttl time.Duration) error
}

type SMTPNotificationMailer struct {
	host     string
	port     int
	username string
	password string
	from     string
}

func parseNotificationEmailMailerFromEnv(getenv func(string) string) (*SMTPNotificationMailer, error) {
	if getenv == nil {
		return nil, nil
	}
	host := strings.TrimSpace(getenv("OPL_NOTIFICATION_EMAIL_SMTP_HOST"))
	portRaw := strings.TrimSpace(getenv("OPL_NOTIFICATION_EMAIL_SMTP_PORT"))
	username := strings.TrimSpace(getenv("OPL_NOTIFICATION_EMAIL_SMTP_USERNAME"))
	password := getenv("OPL_NOTIFICATION_EMAIL_SMTP_PASSWORD")
	fromRaw := strings.TrimSpace(getenv("OPL_NOTIFICATION_EMAIL_FROM"))

	if host == "" && fromRaw == "" {
		return nil, nil
	}
	if host == "" || fromRaw == "" {
		return nil, errors.New("OPL_NOTIFICATION_EMAIL_SMTP_HOST and OPL_NOTIFICATION_EMAIL_FROM must both be set")
	}
	if strings.ContainsAny(host, "\r\n \t") {
		return nil, errors.New("invalid OPL_NOTIFICATION_EMAIL_SMTP_HOST")
	}
	fromAddr, err := mail.ParseAddress(fromRaw)
	if err != nil || strings.ContainsAny(fromRaw, "\r\n") || fromAddr.Address == "" {
		return nil, fmt.Errorf("invalid OPL_NOTIFICATION_EMAIL_FROM: %q", fromRaw)
	}
	port := 587
	if portRaw != "" {
		parsedPort, convErr := strconv.Atoi(portRaw)
		if convErr != nil || parsedPort <= 0 || parsedPort > 65535 {
			return nil, fmt.Errorf("invalid OPL_NOTIFICATION_EMAIL_SMTP_PORT: %q", portRaw)
		}
		port = parsedPort
	}
	return &SMTPNotificationMailer{
		host:     host,
		port:     port,
		username: username,
		password: password,
		from:     fromAddr.String(),
	}, nil
}

// ConfigureNotificationEmailFromEnv configures SMTP delivery for account
// notification-email OTP verification. Leaving SMTP settings unset keeps
// verification unconfigured without blocking startup.
func (s *Service) ConfigureNotificationEmailFromEnv(getenv func(string) string) error {
	if s == nil {
		return nil
	}
	mailer, err := parseNotificationEmailMailerFromEnv(getenv)
	if err != nil {
		return err
	}
	if getenv != nil {
		s.notificationEmailQuota = notificationEmailLimits{
			actor:  parseNotificationEmailLimit(getenv("OPL_NOTIFICATION_EMAIL_ACTOR_DAILY_LIMIT")),
			global: parseNotificationEmailLimit(getenv("OPL_NOTIFICATION_EMAIL_GLOBAL_DAILY_LIMIT")),
		}
	}
	s.notificationEmailMailer = mailer
	return nil
}

// SetNotificationEmailMailer installs a test or custom mailer for verification codes.
func (s *Service) SetNotificationEmailMailer(mailer NotificationEmailMailer) {
	if s == nil {
		return
	}
	s.notificationEmailMailer = mailer
}

func (m *SMTPNotificationMailer) SendVerificationCode(ctx context.Context, toEmail, code string, ttl time.Duration) error {
	cleanTo, err := normalizeNotificationEmailAddress(toEmail)
	if err != nil {
		return err
	}
	if strings.ContainsAny(code, "\r\n") || strings.ContainsAny(m.from, "\r\n") {
		return errors.New("invalid email header character")
	}
	fromParsed, err := mail.ParseAddress(m.from)
	if err != nil || fromParsed.Address == "" {
		return errors.New("invalid notification sender address")
	}
	minutes := max(1, int((ttl+time.Minute-1)/time.Minute))
	subject := "OPL Cloud Notification Email Verification Code"
	body := fmt.Sprintf(
		"Your OPL Cloud notification email verification code is: %s\r\n\r\n"+
			"This code expires in %d minutes. If you did not request this, you can safely ignore this message.\r\n",
		code, minutes,
	)
	msg := strings.Join([]string{
		fmt.Sprintf("From: %s", m.from),
		fmt.Sprintf("To: %s", cleanTo),
		fmt.Sprintf("Subject: %s", subject),
		"MIME-Version: 1.0",
		`Content-Type: text/plain; charset="UTF-8"`,
		"",
		body,
	}, "\r\n")

	addr := net.JoinHostPort(m.host, strconv.Itoa(m.port))
	dialer := net.Dialer{Timeout: 10 * time.Second}
	tlsCfg := &tls.Config{ServerName: m.host, MinVersion: tls.VersionTLS12}

	var conn net.Conn
	if m.port == 465 {
		conn, err = tls.DialWithDialer(&dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	client, err := smtp.NewClient(conn, m.host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer client.Close()

	if m.port != 465 {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return err
			}
		}
	}
	if m.username != "" {
		if err := client.Auth(smtp.PlainAuth("", m.username, m.password, m.host)); err != nil {
			return err
		}
	}
	if err := client.Mail(fromParsed.Address); err != nil {
		return err
	}
	if err := client.Rcpt(cleanTo); err != nil {
		return err
	}
	wc, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write([]byte(msg)); err != nil {
		_ = wc.Close()
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return client.Quit()
}

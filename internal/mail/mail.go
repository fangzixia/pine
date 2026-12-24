// Package mail 负责发送账号激活与密码重置等事务性邮件。
// 未配置 SMTP 时退化为日志发送器：邮件内容（含一次性链接）写入服务端日志，便于开发联调与运维排查。
package mail

import (
	"context"
	"fmt"
	"log/slog"
	"mime"
	"net/smtp"
	"slices"
	"strings"
	"sync"

	"matrix/internal/config"
)

// Message 表示一封纯文本事务邮件。
type Message struct {
	To      string
	Subject string
	Text    string
}

// Sender 定义邮件发送接口，便于测试注入捕获实现。
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// LogSender 在未配置 SMTP 时将邮件内容写入服务日志。
type LogSender struct {
	logger *slog.Logger
}

// NewLogSender 创建日志邮件发送器。
func NewLogSender(logger *slog.Logger) *LogSender {
	if logger == nil {
		logger = slog.Default()
	}
	return &LogSender{logger: logger}
}

// Send 记录邮件内容；subject 与正文均进入日志，供运维提取一次性链接。
func (l *LogSender) Send(_ context.Context, msg Message) error {
	l.logger.Info("未配置 SMTP，邮件仅输出到日志", "to", msg.To, "subject", msg.Subject, "text", msg.Text)
	return nil
}

// CaptureSender 将邮件保存在内存中，供单元测试断言与提取链接。
type CaptureSender struct {
	mu       sync.Mutex
	messages []Message
}

// NewCaptureSender 创建捕获型发送器。
func NewCaptureSender() *CaptureSender {
	return &CaptureSender{}
}

// Send 保存邮件副本。
func (c *CaptureSender) Send(_ context.Context, msg Message) error {
	c.mu.Lock()
	c.messages = append(c.messages, msg)
	c.mu.Unlock()
	return nil
}

// Messages 返回已捕获的全部邮件。
func (c *CaptureSender) Messages() []Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Message, len(c.messages))
	copy(out, c.messages)
	return out
}

// LastTo 返回发往指定邮箱的最后一封邮件。
func (c *CaptureSender) LastTo(to string) (Message, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range slices.Backward(c.messages) {
		if strings.EqualFold(v.To, strings.TrimSpace(to)) {
			return v, true
		}
	}
	return Message{}, false
}

// Reset 清空捕获队列。
func (c *CaptureSender) Reset() {
	c.mu.Lock()
	c.messages = nil
	c.mu.Unlock()
}

type smtpSender struct {
	addr     string
	username string
	password string
	from     string
}

// Send 通过 SMTP（服务端支持时自动 STARTTLS）发送纯文本邮件。
func (s *smtpSender) Send(_ context.Context, msg Message) error {
	to := strings.TrimSpace(msg.To)
	if to == "" {
		return fmt.Errorf("收件人为空")
	}
	var auth smtp.Auth
	if s.username != "" {
		host, _, _ := strings.Cut(s.addr, ":")
		auth = smtp.PlainAuth("", s.username, s.password, host)
	}
	body := buildMIME(s.from, to, msg.Subject, msg.Text)
	return smtp.SendMail(s.addr, auth, envelopeAddress(s.from), []string{to}, body)
}

func buildMIME(from, to, subject, text string) []byte {
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + to + "\r\n")
	b.WriteString("Subject: " + mime.BEncoding.Encode("UTF-8", subject) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(strings.ReplaceAll(text, "\n", "\r\n"))
	return []byte(b.String())
}

// envelopeAddress 从 "Name <addr@example.com>" 形式中提取纯邮箱地址供 SMTP 信封使用。
func envelopeAddress(from string) string {
	if i := strings.LastIndex(from, "<"); i >= 0 {
		if j := strings.Index(from[i:], ">"); j > 0 {
			return strings.TrimSpace(from[i+1 : i+j])
		}
	}
	return strings.TrimSpace(from)
}

// New 根据配置创建邮件发送器：配置了 SMTP_HOST 时使用 SMTP，否则退化为日志发送器。
func New(cfg config.Config, logger *slog.Logger) Sender {
	if logger == nil {
		logger = slog.Default()
	}
	if strings.TrimSpace(cfg.SMTPHost) == "" {
		logger.Warn("未配置 MATRIX_SMTP_HOST，账号激活与密码重置链接将仅输出到服务端日志；生产环境请配置 SMTP")
		return NewLogSender(logger)
	}
	port := cfg.SMTPPort
	if port <= 0 {
		port = 587
	}
	return &smtpSender{
		addr:     fmt.Sprintf("%s:%d", cfg.SMTPHost, port),
		username: cfg.SMTPUsername,
		password: cfg.SMTPPassword,
		from:     cfg.SMTPFrom,
	}
}

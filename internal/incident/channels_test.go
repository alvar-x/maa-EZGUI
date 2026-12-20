package incident

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestTelegramResponse(t *testing.T) {
	for body, want := range map[string]bool{`{"ok":true}`: true, `{"ok":false}`: false, "invalid": false} {
		if accepted("api.telegram.org", strings.NewReader(body)) != want {
			t.Fatal(body)
		}
	}
}

func TestSMTPConversation(t *testing.T) {
	// net/smtp permits PLAIN on localhost. Exercise the conversation in memory.
	c, s := net.Pipe()
	defer c.Close()
	defer s.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	n := ExtraChannels{SMTPHost: "localhost", SMTPFrom: "sender@example.org", SMTPTo: "receiver@example.org", SMTPPassword: "dummy"}
	done := make(chan error, 1)
	go func() { done <- n.sendMail(c, "通知", "任务失败") }()
	r := bufio.NewReader(s)
	fmt.Fprint(s, "220 localhost ready\r\n")
	for _, step := range [][2]string{{"EHLO ", "250-localhost\r\n250 AUTH PLAIN"}, {"AUTH PLAIN ", "235 OK"}, {"MAIL FROM:<sender@example.org>", "250 OK"}, {"RCPT TO:<receiver@example.org>", "250 OK"}, {"DATA", "354 send"}} {
		line, err := r.ReadString('\n')
		if err != nil || !strings.HasPrefix(line, step[0]) {
			t.Fatalf("expected %s: %v", step[0], err)
		}
		fmt.Fprintf(s, "%s\r\n", step[1])
	}
	var msg strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == ".\r\n" {
			break
		}
		msg.WriteString(line)
	}
	if !strings.Contains(msg.String(), "任务失败") || strings.Contains(msg.String(), "dummy") {
		t.Fatal("bad email content")
	}
	fmt.Fprint(s, "250 OK\r\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

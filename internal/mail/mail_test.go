package mail

import (
	"bufio"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
)

// serve answers one SMTP conversation and returns the letter it received.
func serve(t *testing.T, ln net.Listener, dataReply string) <-chan string {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		c := textproto.NewConn(conn)
		_ = c.PrintfLine("220 test")
		for {
			line, err := c.ReadLine()
			if err != nil {
				return
			}
			switch strings.ToUpper(strings.Fields(line)[0]) {
			case "DATA":
				_ = c.PrintfLine("354 go on")
				b, _ := io.ReadAll(c.DotReader())
				got <- string(b)
				_ = c.PrintfLine("%s", dataReply)
			case "QUIT":
				_ = c.PrintfLine("221 bye")
				return
			default:
				_ = c.PrintfLine("250 ok")
			}
		}
	}()
	return got
}

func TestSMTPSend(t *testing.T) {
	m := Message{
		To: "anna@example.com", Subject: "Код для нового пароля: 012345",
		Text: "012345\n\nНикому его не говори.\n", HTML: "<p>Никому его не говори.</p>",
	}
	from := mail.Address{Name: "Sharespences", Address: "noreply@sharespences.test"}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	got := serve(t, ln, "250 accepted")
	if err := (SMTP{Addr: ln.Addr().String(), From: from}).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bufio.NewReader(strings.NewReader(<-got)))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subject != m.Subject {
		t.Errorf("subject %q, %v", subject, err)
	}
	if msg.Header.Get("From") != from.String() || msg.Header.Get("To") != "<anna@example.com>" || msg.Header.Get("Message-Id") == "" {
		t.Errorf("headers: %v", msg.Header)
	}
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(msg.Body, params["boundary"])
	for _, want := range [][2]string{{"text/plain; charset=utf-8", m.Text}, {"text/html; charset=utf-8", m.HTML}} {
		// The raw part: NextPart would hide the transfer encoding.
		p, err := parts.NextRawPart()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(p))
		if err != nil {
			t.Fatal(err)
		}
		if p.Header.Get("Content-Type") != want[0] || strings.ReplaceAll(string(body), "\r\n", "\n") != want[1] {
			t.Errorf("part %q = %q", p.Header.Get("Content-Type"), body)
		}
	}

	serve(t, ln, "550 refused")
	if err := (SMTP{Addr: ln.Addr().String(), From: from}).Send(context.Background(), m); err == nil {
		t.Error("a refused letter counts as sent")
	}
}

package auth

import (
	"embed"
	"html/template"
	"strings"

	"github.com/sqkrv/sharespences/internal/mail"
)

//go:embed letters/code.html
var letterFiles embed.FS

var codeLetter = template.Must(template.ParseFS(letterFiles, "letters/code.html"))

// The words around a code. The non-breaking spaces are for the HTML part; the
// plain text gets ordinary ones.
var letterWords = map[Purpose]struct{ subject, text, note string }{
	PurposeRegistration: {
		subject: "Код для регистрации",
		text:    "Введи этот код в Sharespences, чтобы закончить регистрацию. Код действует 15\u00a0минут.",
		note:    "Если это не ты\u00a0— просто проигнорируй письмо.",
	},
	PurposePassword: {
		subject: "Код для нового пароля",
		text:    "Введи этот код в Sharespences, чтобы задать новый пароль. Код действует 15\u00a0минут.",
		note:    "Никому его не говори. Если это не ты\u00a0— просто проигнорируй письмо, пароль не изменится.",
	},
	PurposeAddress: {
		subject: "Код для новой почты",
		text:    "Введи этот код в Sharespences, чтобы сменить почту. Код действует 15\u00a0минут.",
		note:    "Если это не ты\u00a0— просто проигнорируй письмо.",
	},
}

func letter(purpose Purpose, to, code string) (mail.Message, error) {
	w := letterWords[purpose]
	subject := w.subject + ": " + code
	var html strings.Builder
	err := codeLetter.Execute(&html, struct{ Subject, Code, Text, Note string }{subject, code, w.text, w.note})
	return mail.Message{
		To:      to,
		Subject: subject,
		Text:    strings.ReplaceAll(code+"\n\n"+w.text+"\n\n"+w.note+"\n", "\u00a0", " "),
		HTML:    html.String(),
	}, err
}

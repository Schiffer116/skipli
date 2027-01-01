package invitation

import (
	"strings"
	"testing"
)

func TestPlain(t *testing.T) {
	for name, want := range map[string]string{
		"Kế hoạch tuần 2.5: Đà Nẵng & Huế": "Kế hoạch tuần 2.5: Đà Nẵng & Huế",
		// The same letters with accents of their own.
		"Kế hoạch":                                 "Kế hoạch",
		"Done. Next…":                              "Done. Next…",
		"Q1/Q2 (draft)":                            "Q1/Q2 (draft)",
		"👩‍💻 Team":                                 "👩‍💻 Team",
		"evil.com":                                 "evil com",
		"Win at https://www.evil.com/a?b=c":        "Win at https www evil com/a?b=c",
		"evil。com and evil．com":                    "evil com and evil com",
		"evil.\u200bcom":                           "evil com",
		"a\r\nBcc: b@c.de\tx":                      "a Bcc: b@c de x",
		"\u202emoc.live\u202c":                     "moc live",
		"http://1.2.3.4/login":                     "http 1 2 3 4/login",
		"http: 1.2.3.4/login":                      "http 1 2 3 4/login",
		"1.2.3.4:8080/login":                       "1 2 3 4:8080/login",
		"www.163.com":                              "www 163 com",
		"mailto:b@c":                               "mailto b@c",
		"evil.\u200dcom":                           "evil \u200dcom",
		"\u3164\u3164":                             "",
		"\u115f\u1160\uffa0\u2800":                 "",
		"\u0301\u200d\ufe0f":                       "",
		"Sprint 12.05.2026 v1.2.3: plan":           "Sprint 12.05.2026 v1.2.3: plan",
		"Nguyễn Thị Ánh-Tuyết":                     "Nguyễn Thị Ánh-Tuyết",
		"O'Brien & Søn ❤️":                         "O'Brien & Søn ❤️",
		"می‌خواهم":                                 "می‌خواهم",
		"김민수":                                      "김민수",
		"line\u2028break\u0000":                    "line break",
		" \n ":                                     "",
		strings.Repeat("ế", 81):                    strings.Repeat("ế", 80) + "…",
		strings.Repeat("a", 79) + "e\u0302\u0301z": strings.Repeat("a", 79) + "…",
	} {
		if got := plain(name); got != want {
			t.Errorf("plain(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestComposeWithoutNames(t *testing.T) {
	subject, body := compose("\u200b", "a@example.com", "\n", "https://skipli.test/boards/b1", "b@example.com")
	if subject != "Someone invited you to a board on Skipli" || !strings.HasPrefix(body, "Someone (a@example.com) invited you to a board on Skipli.\n") {
		t.Errorf("got %q and %q", subject, body)
	}
}

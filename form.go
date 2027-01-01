package main

import (
	"strings"
	"unicode/utf8"

	"github.com/metalgrid/weld/ui"
)

func shorten(value string, limit int) string {
	r := []rune(value)
	if len(r) <= limit {
		return value
	}
	return string(r[:limit-1]) + "…"
}

type caption func(string, float32, float32, float32, ui.Color)

func (p *greeter) form(text caption, x, top float32, bright, muted, white ui.Color) {
	y := top + 214
	status := muted
	message := p.message
	title := ""
	if !p.manual() || p.phase != idle {
		title = shorten(p.name.Text(), 32)
	}
	if p.live == nil {
		if p.phase == secret {
			title = "Password for " + title
		}
		if p.phase == result {
			status = p.ink("success")
			if p.fail {
				status = p.ink("failure")
			}
		}
	} else {
		if prompt := p.live.prompt; prompt != "" {
			title = prompt
			if message == "" {
				message = shorten(p.name.Text(), 32)
			}
		}
		if p.phase == "error" || p.phase == "disconnected" {
			status = p.ink("failure")
		}
		// Keep long messages available in full instead of clipping the PAM question.
		if utf8.RuneCountInString(title) > 40 || utf8.RuneCountInString(message) > 50 || strings.ContainsAny(title+message, "\r\n") {
			notice := strings.TrimSpace(title + "\n" + message)
			if p.noticeText != notice {
				p.noticeText = notice
				p.notice.SetText(notice)
				p.scroll.SetOffset(ui.Point{})
			}
			p.boxes["notice"] = centered(x, top+188, p.panel.Width-60, 64)
			title = ""
			message = ""
			y = top + 252
		}
	}
	if title != "" {
		text(title, x, top+172, 14, muted)
	}
	if message != "" {
		text(message, x, top+259, 13, status)
	}
	button := func(id ui.ID, label string, cx, width float32, color ui.Color) {
		p.boxes[id] = centered(cx, y, width, 40)
		text(label, cx, y, 14, color)
	}
	switch p.phase {
	case idle:
		if len(p.sessionNames) == 0 {
			return
		}
		if p.faceOffered() {
			x -= 68
			offset := float32(143)
			if p.manual() {
				offset = 252
			}
			button("face", "Face sign-in", x+offset, 116, bright)
		}
		if p.manual() {
			p.boxes["username"] = centered(x-61, y, 246, 40)
			button("submit", "Sign in  →", x+129, 110, white)
		} else {
			button("submit", "Sign in", x, 146, white)
		}
	case secret, "visible":
		id := ui.ID("password")
		label := "Sign in  →"
		if p.phase == "visible" {
			id = "answer"
		}
		if p.live != nil {
			label = "Submit  →"
		}
		if p.faceOffered() {
			// Keep Submit and Cancel stationary if enrollment arrives while typing.
			left := max(p.panel.X+12, x-325)
			button("face", "Face sign-in", left+58, 116, bright)
			start, end := left+128, x+11
			p.boxes[id] = centered((start+end)/2, y, end-start, 40)
		} else {
			p.boxes[id] = centered(x-112, y, 246, 40)
		}
		button("submit", label, x+78, 110, white)
		button("cancel", "Cancel", x+189, 88, bright)
	case "info", "error":
		button("continue", "Continue", x-55, 124, white)
		button("cancel", "Cancel", x+65, 92, bright)
	case result:
		button("continue", "Continue", x, 124, white)
	case waiting, "cancelling":
		button("cancel", "Cancel", x, 124, bright)
	case "disconnected":
		button("exit", "Exit", x, 124, bright)
	}
}

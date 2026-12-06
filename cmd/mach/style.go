package main

import (
	"io"
	"os"

	"golang.org/x/term"
)

type styler struct{ on bool }

var terminalIsTerminal = term.IsTerminal

func styleFor(out io.Writer, json bool) styler {
	file, ok := out.(*os.File)
	return styler{on: ok && !json && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" && terminalIsTerminal(int(file.Fd()))}
}

func (s styler) wrap(code, text string) string {
	if !s.on || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (s styler) Bold(text string) string   { return s.wrap("1", text) }
func (s styler) Cyan(text string) string   { return s.wrap("36", text) }
func (s styler) Green(text string) string  { return s.wrap("32", text) }
func (s styler) Yellow(text string) string { return s.wrap("33", text) }
func (s styler) Red(text string) string    { return s.wrap("31", text) }
func (s styler) Dim(text string) string    { return s.wrap("2", text) }

func (s styler) ErrorPrefix() string { return s.wrap("1;31", "Error:") }

func printError(out io.Writer, message string) {
	printErrorFor(out, styleFor(out, false), message)
}

func printErrorFor(out io.Writer, style styler, message string) {
	if style.on {
		message = style.ErrorPrefix() + " " + message
	}
	fprintln(out, message)
}

func fprintln(out io.Writer, text string) {
	_, _ = io.WriteString(out, text+"\n")
}

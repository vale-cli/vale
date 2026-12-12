//go:build js

package core

import "fmt"

// A browser shows an error as text, so the banner has no colors and the
// build has no terminal library.

func styleCode(code string) string { return code }

func styleWarning(code string) string { return code }

func styleStopped(msg string) string { return msg }

func styleGutter(n int) string { return fmt.Sprintf("%4d", n) }

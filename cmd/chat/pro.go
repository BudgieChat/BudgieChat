//go:build pro

package main

// the closed Pro module; its init registers it with package pro
import _ "github.com/budgiechat/budgie-pro"

// proRevision is the chat-pro commit inside, which make release sets
var proRevision = "unknown"

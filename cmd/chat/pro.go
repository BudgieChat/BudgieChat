//go:build pro

package main

// the closed Pro module in budgie-cloud; its init registers it with package pro
import _ "github.com/budgiechat/budgie-cloud/pro"

// proRevision is the last budgie-cloud/pro commit inside, which make release sets
var proRevision = "unknown"

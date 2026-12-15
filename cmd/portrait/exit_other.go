//go:build !windows

package main

import "os"

func exitProcess(code int) { os.Exit(code) }

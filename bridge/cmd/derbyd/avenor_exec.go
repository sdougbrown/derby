package main

import (
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
)

// Pass a complete environment to exec so nothing from the service manager leaks through.
func avenorExec(args []string) error {
	invalid := errors.New("invalid avenor-exec arguments or environment file")
	if len(args) < 4 || args[0] != "--env-file" || args[2] != "--" {
		return invalid
	}
	f, err := os.Open(args[1])
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return invalid
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	env := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	for _, entry := range env {
		if strings.IndexByte(entry, '=') <= 0 {
			return invalid
		}
	}
	return syscall.Exec(args[3], args[3:], env)
}

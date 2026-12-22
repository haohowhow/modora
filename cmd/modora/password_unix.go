//go:build linux

package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func readAdminPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	termios, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		// Stdin is not a TTY (e.g., piped); read a single line.
		reader := bufio.NewReader(os.Stdin)
		line, readErr := reader.ReadString('\n')
		if readErr != nil && len(line) == 0 {
			return "", fmt.Errorf("read password: %w", readErr)
		}
		return strings.TrimRight(line, "\r\n"), nil
	}

	readHidden := func(prompt string) (string, error) {
		fmt.Fprint(os.Stderr, prompt)
		oldState := *termios
		newState := oldState
		newState.Lflag &^= unix.ECHO
		if err := unix.IoctlSetTermios(fd, unix.TCSETS, &newState); err != nil {
			return "", fmt.Errorf("disable terminal echo: %w", err)
		}
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		restore := func() {
			_ = unix.IoctlSetTermios(fd, unix.TCSETS, &oldState)
		}
		doneCh := make(chan struct{})
		go func() {
			select {
			case sig := <-sigCh:
				restore()
				fmt.Fprintln(os.Stderr)
				signal.Stop(sigCh)
				if s, ok := sig.(syscall.Signal); ok {
					_ = syscall.Kill(os.Getpid(), s)
				}
				os.Exit(130)
			case <-doneCh:
			}
		}()
		defer func() {
			close(doneCh)
			signal.Stop(sigCh)
			restore()
			fmt.Fprintln(os.Stderr)
		}()
		reader := bufio.NewReader(os.Stdin)
		line, err := reader.ReadString('\n')
		if err != nil && len(line) == 0 {
			return "", fmt.Errorf("read password: %w", err)
		}
		return strings.TrimRight(line, "\r\n"), nil
	}

	first, err := readHidden("Admin password (min 8 chars): ")
	if err != nil {
		return "", err
	}
	second, err := readHidden("Confirm password: ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", errors.New("passwords do not match")
	}
	return first, nil
}

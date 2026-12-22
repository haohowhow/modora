//go:build !linux && !darwin

package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

func readAdminPassword() (string, error) {
	fmt.Fprint(os.Stderr, "Admin password (min 8 chars): ")
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", fmt.Errorf("read password: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

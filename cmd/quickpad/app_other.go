//go:build !darwin

package main

import (
	"context"
	"errors"
)

func runApp(context.Context) error {
	return errors.New("the menu bar app is for macOS. Here, use: quickpad run")
}

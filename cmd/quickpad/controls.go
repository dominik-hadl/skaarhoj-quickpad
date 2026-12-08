package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/service"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/sheet"
)

// controls says what every control does on every page, for the
// configuration that "quickpad run" would use.
func controls(args []string) error {
	fs := flag.NewFlagSet("controls", flag.ExitOnError)
	file := fs.String("config", "", "configuration `file`")
	page := fs.String("html", "", "write a web page to this `file` instead, which draws the controls as they sit on the panel")
	fs.Parse(args)
	if fs.NArg() > 0 {
		return errors.New("controls takes no arguments, only options")
	}
	files, err := configFiles(*file)
	if err != nil {
		return err
	}
	cfg, from, err := service.LoadConfig(files)
	if err != nil {
		return err
	}
	s := sheet.New(cfg, from)
	if *page == "" {
		fmt.Print(s.Text())
		return nil
	}
	if err := writeControlsPage(s, *page); err != nil {
		return err
	}
	fmt.Println("Wrote", *page)
	return nil
}

// writeControlsPage writes the sheet as a web page.
func writeControlsPage(s sheet.Sheet, file string) error {
	page, err := s.HTML()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, page, 0o644)
}

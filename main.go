package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

const version = "1.1.1"

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "File-Lock", "target.txt"), nil
}

func readLine(reader *bufio.Reader) (string, error) {
	line, err := reader.ReadString('\n')
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), err
}

func passphrase(confirm bool) (string, error) {
	value, err := readSecret("  Passphrase: ")
	defer clear(value)
	fmt.Println()
	if err != nil {
		return "", fmt.Errorf("read hidden passphrase from terminal: %w", err)
	}
	if !confirm {
		return string(value), nil
	}
	if !utf8.Valid(value) || utf8.RuneCount(value) < 12 || strings.TrimSpace(string(value)) == "" {
		return "", errors.New("use at least 12 characters; five or more random words are better")
	}
	again, err := readSecret("  Confirm:    ")
	fmt.Println()
	defer clear(again)
	if err != nil {
		return "", err
	}
	if string(value) != string(again) {
		return "", errors.New("passphrases differ; nothing was changed")
	}
	return string(value), nil
}

func readSecret(prompt string) (value []byte, result error) {
	fd := int(os.Stdin.Fd())
	// Disable echo before the prompt so an immediate paste stays hidden.
	restore, err := hideInput(fd)
	if err != nil {
		return nil, err
	}
	interrupts := make(chan os.Signal, 1)
	finished := make(chan struct{})
	signal.Notify(interrupts, os.Interrupt)
	go func() {
		select {
		case <-interrupts:
			restore()
			os.Exit(130)
		case <-finished:
		}
	}()
	defer func() {
		signal.Stop(interrupts)
		close(finished)
		result = errors.Join(result, restore())
	}()
	fmt.Print(prompt)
	return term.ReadPassword(fd)
}

func setup(reader *bufio.Reader, config string) (string, error) {
	fmt.Print("\n  Paste the full path to your file or moved .age file:\n  > ")
	line, err := readLine(reader)
	if err != nil {
		return "", err
	}
	path, err := cleanPath(line)
	if err != nil {
		return "", err
	}
	f, err := openSource(path)
	if err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		return "", err
	}
	if err := os.WriteFile(config, []byte(path), 0600); err != nil {
		return "", fmt.Errorf("save selected path: %w", err)
	}
	return path, nil
}

type fileState string

const (
	noSelection fileState = "No file selected"
	unlocked    fileState = "Unlocked"
	locked      fileState = "Locked"
	bothCopies  fileState = "Both copies exist | check them before continuing"
	unavailable fileState = "Missing or inaccessible | close other editors or use 0 to select the file"
	badHeader   fileState = "No binary age header | check the file before trying to unlock it"
	badName     fileState = "Age header found | restore the .age extension and select the file again"
)

func status(target string) fileState {
	if target == "" {
		return noSelection
	}
	plain, vault := filePaths(target)
	_, p := os.Lstat(plain)
	_, v := os.Lstat(vault)
	if p == nil && v == nil {
		return bothCopies
	}
	if p == nil && errors.Is(v, os.ErrNotExist) {
		return inspectFile(plain, unlocked)
	}
	if v == nil && errors.Is(p, os.ErrNotExist) {
		return inspectFile(vault, locked)
	}
	return unavailable
}

// A filename alone cannot identify a vault. Unlock still authenticates the whole file.
func inspectFile(path string, expected fileState) fileState {
	f, err := openSource(path)
	if err != nil {
		return unavailable
	}
	hasHeader, err := encrypted(f)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return unavailable
	}
	if expected == locked && !hasHeader {
		return badHeader
	}
	if expected == unlocked && hasHeader {
		return badName
	}
	return expected
}

func (state fileState) checkAction(lock bool) error {
	switch state {
	case noSelection:
		return errors.New("press 0 to select a file first")
	case locked:
		if lock {
			return errors.New("only the .age file exists; choose 2 to unlock it")
		}
	case unlocked:
		if !lock {
			return errors.New("no .age file found; use setup if you moved it")
		}
	default:
		return errors.New(string(state))
	}
	return nil
}

func run(reader *bufio.Reader) error {
	config, err := configPath()
	if err != nil {
		return err
	}
	var target string
	data, err := os.ReadFile(config)
	if err == nil {
		target, err = cleanPath(string(data))
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Printf("  Saved path unavailable: %v\n", err)
	}
	for {
		fmt.Printf("\n  FILE LOCK  /  %s\n  ────────────────────────────────────\n", version)
		if target != "" {
			fmt.Printf("  %s\n", target)
		}
		fmt.Printf("  %s\n\n  [0] Setup    [1] Lock    [2] Unlock    [Q] Quit\n\n  > ", status(target))
		choice, err := readLine(reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		choice = strings.TrimSpace(choice)
		switch strings.ToLower(choice) {
		case "q":
			return nil
		case "0":
			path, err := setup(reader, config)
			if err != nil {
				fmt.Printf("\n  Error: %v\n", err)
			} else {
				target = path
				fmt.Println("\n  Path saved. Your passphrase is never saved.")
			}
		case "1", "2":
			lock := choice == "1"
			err := status(target).checkAction(lock)
			if err == nil {
				var password string
				if lock {
					fmt.Println("\n  Keep your passphrase. There is no reset or recovery key.")
				}
				password, err = passphrase(lock)
				if err == nil {
					fmt.Println("  Working. Keep this window open...")
					var output string
					output, err = transform(target, password, lock)
					password = ""
					if err == nil {
						fmt.Printf("\n  Done: %s\n", output)
					}
				}
			}
			if err != nil {
				fmt.Printf("\n  Error: %v\n", err)
			}
		default:
			fmt.Println("\n  Choose 0, 1, 2 or Q.")
		}
	}
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("File Lock " + version)
		return
	}
	if len(os.Args) != 1 {
		fmt.Fprintf(os.Stderr, "Usage: %s [--version]\n", filepath.Base(os.Args[0]))
		os.Exit(1)
	}
	if err := run(bufio.NewReader(os.Stdin)); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

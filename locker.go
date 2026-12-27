package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"filippo.io/age"
)

const ageHeader = "age-encryption.org/v1\n"

func cleanPath(path string) (string, error) {
	// Trailing whitespace can be part of the filename, including in saved paths.
	path = strings.TrimLeftFunc(path, unicode.IsSpace)
	if strings.HasPrefix(path, `"`) {
		path = strings.TrimSpace(path)
		if len(path) >= 2 && path[len(path)-1] == '"' {
			path = path[1 : len(path)-1]
		}
	}
	if _, name := filepath.Split(path); name == "" || name == "." || name == ".." {
		return "", errors.New("the path must end with a file name")
	}
	return cleanLocalPath(path)
}

func filePaths(target string) (plain, vault string) {
	if ext := filepath.Ext(target); strings.EqualFold(ext, ".age") {
		return strings.TrimSuffix(target, ext), target
	}
	return target, target + ".age"
}

func encrypted(f *os.File) (bool, error) {
	var header [len(ageHeader)]byte
	n, err := f.ReadAt(header[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	return n == len(header) && string(header[:]) == ageHeader, nil
}

func transform(target, password string, lock bool) (destination string, result error) {
	target, err := cleanPath(target)
	if err != nil {
		return "", err
	}
	plain, vault := filePaths(target)
	if vault == target {
		// Removing .age can expose an invalid filename, e.g. a trailing dot on Windows.
		if checked, err := cleanPath(plain); err != nil || checked != plain {
			return "", errors.New("rename the .age file so it restores to a valid filename")
		}
	}
	path, destination := plain, vault
	if !lock {
		path, destination = vault, plain
	}
	releaseParents, err := holdParents(path)
	if err != nil {
		return "", err
	}
	defer releaseParents()
	source, err := openSource(path)
	if err != nil {
		return "", err
	}
	originalInfo, err := source.Stat()
	if err != nil {
		source.Close()
		return "", err
	}
	var stage *os.File
	var stageDir string
	defer func() {
		result = errors.Join(result, source.Close())
		if stage != nil {
			result = errors.Join(result, stage.Close())
		}
		if stageDir != "" {
			result = errors.Join(result, cleanupStage(stageDir))
		}
	}()
	isEncrypted, err := encrypted(source)
	if err != nil {
		return "", err
	}
	if lock && (isEncrypted || strings.EqualFold(filepath.Ext(path), ".age")) {
		return "", errors.New("file is already encrypted or has a reserved .age extension")
	}
	if !lock && !isEncrypted {
		return "", errors.New("unlock requires a binary age file ending in .age")
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("destination already exists or cannot be checked; nothing was changed")
	}
	stageDir, err = privateDirectory(filepath.Dir(path))
	if err != nil {
		return "", fmt.Errorf("create private staging directory: %w", err)
	}
	stagePath := filepath.Join(stageDir, "data")
	stage, err = createStage(stagePath)
	if err != nil {
		return "", err
	}
	if lock {
		err = encryptVerified(stage, source, password)
	} else {
		err = decryptTo(stage, source, password)
	}
	if err == nil {
		err = stage.Sync()
	}
	if err != nil {
		return "", fmt.Errorf("operation failed; source was kept: %w", err)
	}
	if err := publish(stage, destination); err != nil {
		return "", err
	}
	if err := removeSource(source, stageDir, originalInfo); err != nil {
		return destination, fmt.Errorf("published %q, but source removal failed; check both paths before cleanup: %w", destination, err)
	}
	return destination, nil
}

func encryptVerified(out *os.File, in io.ReadSeeker, password string) error {
	recipient, err := age.NewScryptRecipient(password)
	if err != nil {
		return err
	}
	w, err := age.Encrypt(out, recipient)
	if err != nil {
		return err
	}
	original := sha256.New()
	if _, err := io.Copy(w, io.TeeReader(in, original)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return err
	}
	verified := sha256.New()
	if err := decryptTo(verified, out, password); err != nil {
		return fmt.Errorf("verify encrypted copy: %w", err)
	}
	if !bytes.Equal(original.Sum(nil), verified.Sum(nil)) {
		return errors.New("verification failed; source was kept")
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return err
	}
	current := sha256.New()
	if _, err := io.Copy(current, in); err != nil {
		return err
	}
	if !bytes.Equal(original.Sum(nil), current.Sum(nil)) {
		return errors.New("source changed during encryption; source was kept")
	}
	return nil
}

func cleanupStage(dir string) error {
	err := os.Remove(filepath.Join(dir, "data"))
	if err == nil || errors.Is(err, os.ErrNotExist) {
		// A quarantined source must survive every failure, including cleanup.
		err = os.Remove(dir)
	}
	if err != nil {
		return fmt.Errorf("check staging directory %q for plaintext and recover any file named 'original' before cleanup: %w", dir, err)
	}
	return nil
}

func decryptTo(out io.Writer, in io.Reader, password string) error {
	identity, err := age.NewScryptIdentity(password)
	if err != nil {
		return err
	}
	// Accept age's standard work factor while bounding hostile header resource use.
	identity.SetMaxWorkFactor(18)
	r, err := age.Decrypt(in, identity)
	if err != nil {
		return fmt.Errorf("wrong passphrase or invalid age header: %w", err)
	}
	if _, err := io.Copy(out, r); err != nil {
		return fmt.Errorf("authentication or write failed: %w", err)
	}
	return nil
}

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"

	"doot/internal/sigv1"
)

// keygen makes an Ed25519 key pair for signed requests (task 19). The private
// key is written to --out with mode 0600 and never printed; the public key is
// printed for the colleague who registers you.
func keygen(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("keygen", stderr)
	out := fs.String("out", "", "file for the private key (must not exist)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" || fs.NArg() != 0 {
		return errors.New("usage: doot keygen --out FILE")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := writeKey(*out, priv); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "private key written to %s (keep it secret; it is not printed)\n", *out)
	fmt.Fprintf(stdout, "public key: %s\n", sigv1.EncodePublicKey(pub))
	fmt.Fprintln(stdout, "Send the public key to your colleague. They run:")
	fmt.Fprintln(stdout, "  doot caller add --name \"<your name>\" --topics <topics> --public-key <public key>")
	fmt.Fprintf(stdout, "and give you the caller id. Then set %s=%s and %s=<caller id>.\n", askKeyFileEnv, *out, askCallerEnv)
	return nil
}

// writeKey writes a private key to a new file only you can read.
func writeKey(path string, priv ed25519.PrivateKey) error {
	pemBytes, err := sigv1.MarshalPrivateKey(priv)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("could not create the key file: %w", err)
	}
	if _, err := f.Write(pemBytes); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}

// loadPrivateKey reads a key file from keygen. Like ssh, it refuses a file
// that other users can read.
func loadPrivateKey(path string) (ed25519.PrivateKey, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("could not read the key file: %w", err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("the key file %s is readable by other users; run chmod 600 on it", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("could not read the key file: %w", err)
	}
	return sigv1.ParsePrivateKey(b)
}

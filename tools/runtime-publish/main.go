// Command runtime-publish publishes verified FineWine packages to R2.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"pinion/internal/wine"
)

func keygen(path string, output io.Writer) error {
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(key.Seed())
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	_, err = fmt.Fprintln(output, base64.StdEncoding.EncodeToString(public))
	return err
}

func run() error {
	var o wine.PublishOptions
	gen := flag.Bool("keygen", false, "create a private seed exclusively and print only the base64 public key")
	flag.StringVar(&o.KeyPath, "key", ".local/runtime-signing.key", "Ed25519 seed file")
	flag.StringVar(&o.KeyID, "key-id", "k1", "embedded key ID")
	flag.StringVar(&o.Archive, "archive", "", "full archive (uploads unless -offline or -verify-only)")
	flag.Func("delta-from", "historical full archive, repeat up to three times", func(s string) error { o.DeltaFrom = append(o.DeltaFrom, s); return nil })
	flag.StringVar(&o.MinVersion, "min-app-version", "", "minimum stable app version")
	flag.StringVar(&o.MaxVersion, "max-app-version", "", "maximum stable app version")
	flag.BoolVar(&o.PublishChannel, "publish-channel", false, "publish stable after object verification")
	flag.BoolVar(&o.Initialize, "init-channel", false, "require missing stable and create sequence 1")
	flag.StringVar(&o.RemoveRelease, "remove-release", "", "withdraw release ID")
	flag.StringVar(&o.RemoveDelta, "remove-delta", "", "withdraw TO:FROM")
	flag.BoolVar(&o.VerifyOnly, "verify-only", false, "verify remote objects and signed channel without uploading")
	flag.BoolVar(&o.Offline, "offline", false, "only rebuild and compare local archives")
	flag.StringVar(&o.Descriptor, "write-descriptor", "", "atomic output path after verified publication")
	flag.BoolVar(&o.AllowR2Dev, "allow-r2-dev", false, "debug objects only on *.r2.dev")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if *gen {
		if o.Archive != "" || o.PublishChannel || o.VerifyOnly || o.Offline || o.Descriptor != "" || o.RemoveDelta != "" || o.RemoveRelease != "" || len(o.DeltaFrom) > 0 {
			return errors.New("keygen is a separate operation")
		}
		return keygen(o.KeyPath, os.Stdout)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	return wine.PublishRuntime(ctx, o)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

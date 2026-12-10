// Command rangka-edge-release makes and signs rangka-edge release manifests (rangka-edge#9). It runs where the
// release key is (CI with the key in a secret, or the owner's machine), never at an outlet.
//
//	rangka-edge-release keygen --out release.key           new Ed25519 key (base64 seed, 0600); prints the public key
//	rangka-edge-release pubkey [--key release.key]          the public key to build into rangka-edge
//	rangka-edge-release sign --version 1.2.0 [--key release.key] [--base-url https://.../v1.2.0/]
//	                    [--percent 25] [--outlet OUT-02 ...] [--notes text] --out manifest.json
//	                    linux/amd64=dist/rangka-edge-linux-amd64 windows/amd64=dist/rangka-edge-windows-amd64.exe ...
//	rangka-edge-release verify --pubkey <base64> manifest.json
//
// The key comes from --key or $RANGKA_EDGE_SIGNING_KEY (base64).
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rangka-os/rangka-edge/internal/update"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: rangka-edge-release keygen|pubkey|sign|verify ...")
		return 2
	}
	fs := flag.NewFlagSet("rangka-edge-release "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	keyFile := fs.String("key", "", "signing key file (default: $RANGKA_EDGE_SIGNING_KEY)")
	fail := func(err error) int { fmt.Fprintf(stderr, "rangka-edge-release %s: %v\n", args[0], err); return 1 }
	switch args[0] {
	case "keygen":
		out := fs.String("out", "", "where to write the key")
		if fs.Parse(args[1:]) != nil {
			return 2
		}
		if *out == "" {
			return fail(errors.New("--out is required"))
		}
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return fail(err)
		}
		f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(f, base64.StdEncoding.EncodeToString(priv.Seed()))
		if err := f.Close(); err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, base64.StdEncoding.EncodeToString(pub))
		return 0
	case "pubkey":
		if fs.Parse(args[1:]) != nil {
			return 2
		}
		k, err := loadKey(*keyFile)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey)))
		return 0
	case "sign":
		version := fs.String("version", "", "release version (what `rangka-edge version` prints)")
		base := fs.String("base-url", "", "URL the binaries are published under (default: next to the manifest)")
		percent := fs.Int("percent", -1, "rollout: share of devices 0-100 (default: everyone)")
		var outlets multi
		fs.Var(&outlets, "outlet", "rollout: an outlet that gets it whatever the percent (repeat)")
		notes := fs.String("notes", "", "release notes")
		out := fs.String("out", "manifest.json", "manifest file to write")
		if fs.Parse(args[1:]) != nil {
			return 2
		}
		k, err := loadKey(*keyFile)
		if err != nil {
			return fail(err)
		}
		m := update.Manifest{Product: update.Product, Version: *version, PublishedAt: time.Now().UTC().Truncate(time.Second),
			Artifacts: map[string]update.Artifact{}, Notes: *notes}
		for _, a := range fs.Args() {
			plat, file, ok := strings.Cut(a, "=")
			if !ok {
				return fail(fmt.Errorf("%q: want GOOS/GOARCH=file", a))
			}
			b, err := os.ReadFile(file)
			if err != nil {
				return fail(err)
			}
			name := filepath.Base(file)
			url := name
			if *base != "" {
				url = strings.TrimRight(*base, "/") + "/" + path.Base(name)
			}
			m.Artifacts[plat] = update.Artifact{URL: url, SHA256: update.SHA256Hex(b), Size: int64(len(b))}
		}
		if *percent >= 0 || len(outlets) > 0 {
			m.Rollout = &update.Rollout{Outlets: outlets}
			if *percent >= 0 {
				p := *percent
				m.Rollout.Percent = &p
			}
		}
		b, err := update.Sign(m, k)
		if err != nil {
			return fail(err)
		}
		if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
			return fail(err)
		}
		plats := make([]string, 0, len(m.Artifacts))
		for p := range m.Artifacts {
			plats = append(plats, p)
		}
		sort.Strings(plats)
		fmt.Fprintf(stdout, "signed %s for %s (key %s)\n", m.Version, strings.Join(plats, ", "), update.KeyID(k.Public().(ed25519.PublicKey)))
		return 0
	case "verify":
		pub := fs.String("pubkey", "", "release public key(s), base64, comma separated")
		if fs.Parse(args[1:]) != nil {
			return 2
		}
		if fs.NArg() != 1 {
			return fail(errors.New("verify takes one manifest file"))
		}
		keys, err := update.ParseKeys(*pub)
		if err != nil {
			return fail(err)
		}
		b, err := os.ReadFile(fs.Arg(0))
		if err != nil {
			return fail(err)
		}
		m, err := update.Verify(b, keys)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "ok: %s %s, %d artifacts\n", m.Product, m.Version, len(m.Artifacts))
		return 0
	}
	fmt.Fprintf(stderr, "unknown command %q (keygen, pubkey, sign, verify)\n", args[0])
	return 2
}

func loadKey(file string) (ed25519.PrivateKey, error) {
	s := os.Getenv("RANGKA_EDGE_SIGNING_KEY")
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		s = string(b)
	}
	if strings.TrimSpace(s) == "" {
		return nil, errors.New("no signing key: --key or $RANGKA_EDGE_SIGNING_KEY")
	}
	return update.ParsePrivateKey(s)
}

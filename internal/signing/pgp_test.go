package signing

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenPGPSignatures(t *testing.T) {
	for _, bits := range []int{2048, 4096} {
		pub, priv, fingerprint, id, err := generateOpenPGP("Arka Release <release@arka.example>", bits, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(fingerprint) != 40 || id != fingerprint[24:] {
			t.Fatalf("invalid fingerprint %s / %s", fingerprint, id)
		}
		message := []byte("Origin: Arka\r\n- dash escaped \t\r\n\r\nContents\n")
		detached, err := SignDetachedASCII([]byte(priv), message)
		if err != nil {
			t.Fatal(err)
		}
		clear, err := SignClearsign([]byte(priv), message)
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyDetachedASCII([]byte(pub), detached, message); err != nil {
			t.Fatal(err)
		}
		if err := VerifyClearsign([]byte(pub), clear); err != nil {
			t.Fatal(err)
		}
		if err := VerifyDetachedASCII([]byte(pub), detached, []byte("changed")); err == nil {
			t.Fatal("accepted changed detached content")
		}
		if err := VerifyClearsign([]byte(pub), bytes.Replace(clear, []byte("Arka"), []byte("Changed"), 1)); err == nil {
			t.Fatal("accepted changed cleartext")
		}
		if bits == 2048 {
			t.Run("GnuPG", func(t *testing.T) { verifyGPG(t, []byte(pub), message, detached, clear) })
		}
	}
}

func verifyGPG(t *testing.T, pub, message, detached, clear []byte) {
	t.Helper()
	gpg, err := exec.LookPath("gpg")
	if err != nil {
		t.Skip("GnuPG not installed")
	}
	dir, err := os.MkdirTemp("", "arka-gpg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, raw []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	run := func(args ...string) {
		cmd := exec.Command(gpg, append([]string{"--batch", "--no-tty", "--no-autostart", "--homedir", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	run("--import", write("public.asc", pub))
	run("--verify", write("signature.asc", detached), write("Release", message))
	run("--verify", write("InRelease", clear))
}

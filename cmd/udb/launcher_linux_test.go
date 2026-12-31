package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/benwiebe/udb-core/internal/launch"
)

func TestMain(m *testing.M) {
	if os.Getenv("UDB_TEST_LAUNCHER") == "1" {
		if strings.HasSuffix(os.Args[0], "-core") {
			fmt.Printf("%d %d\n", os.Getpid(), os.Geteuid())
			os.Exit(0)
		}
		code, err := runLauncher(context.Background(), "", nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestUnprivilegedLauncherBecomesCore(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("this fixture exercises an ordinary non-root launch")
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "udb")
	for _, name := range []string{path, path + "-core"} {
		if err := os.WriteFile(name, data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(path)
	cmd.Env = append(os.Environ(), "UDB_TEST_LAUNCHER=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("launcher failed: %v\n%s", err, out)
	}
	want := strconv.Itoa(cmd.Process.Pid) + " " + strconv.Itoa(os.Geteuid())
	if strings.TrimSpace(string(out)) != want {
		t.Fatalf("Core expected to replace the launcher as %q; got %q", want, out)
	}
}

func TestRejectRootRuntimeAccount(t *testing.T) {
	if os.Geteuid() != 0 {
		if _, err := launch.RuntimeIdentity("root"); err == nil {
			t.Fatal("non-root launcher accepted --run-as")
		}
		return
	}
	t.Setenv("SUDO_UID", "0")
	t.Setenv("SUDO_GID", "0")
	if _, err := launch.RuntimeIdentity(""); err == nil {
		t.Fatal("accepted root as the implicit runtime identity")
	}
	if _, err := launch.RuntimeIdentity("root"); err == nil {
		t.Fatal("accepted root as the explicit runtime identity")
	}
}

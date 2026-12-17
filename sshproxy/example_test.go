package sshproxy_test

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/shubolab/netproxy"
	"github.com/shubolab/netproxy/sshproxy"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Connect to an internal database using a jump host already listed in
// the user's known_hosts file.
func ExampleSSH() {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	verify, err := knownhosts.New(filepath.Join(home, ".ssh", "known_hosts"))
	if err != nil {
		log.Fatal(err)
	}
	key, err := os.ReadFile(filepath.Join(home, ".ssh", "id_ed25519"))
	if err != nil {
		log.Fatal(err)
	}
	// For an encrypted key, use ssh.ParsePrivateKeyWithPassphrase.
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		log.Fatal(err)
	}

	d := netproxy.Chain(sshproxy.SSH{
		Addr: "jump.example.org:22",
		Config: &ssh.ClientConfig{
			User:            "developer",
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
			HostKeyCallback: verify,
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", "db.internal:5432")
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	// Use conn for PostgreSQL traffic.
}

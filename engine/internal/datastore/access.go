// Package datastore holds what the local stores have in common: who may open them.
//
// One server holds the stores of every environment and the masked copies they
// come from. Other containers reach it over Docker's networks, although its port
// is published on loopback only. So the server's own password is random and stays
// with af, and each environment gets a user that sees its own database.
package datastore

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// publicPassword is what every server had before. It stands in published source.
const publicPassword = "antifailure-local-only"

// NewPassword makes the password of a new server.
func NewPassword() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("datastore: make a password for the server: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// Password reads a server's password from its container's settings, where it was
// put when the server was made. Whoever can read those can already run commands
// in the container. public reports a server that an older af made.
func Password(env []string, variable string) (password string, public bool, err error) {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, variable+"="); ok && v != "" {
			return v, v == publicPassword, nil
		}
	}
	return "", false, fmt.Errorf("datastore: the server's container names no password in %s", variable)
}

// UserPassword is the password of the user that sees one database. It follows
// from the server's password, so nothing has to be stored, and two runs at the
// same moment agree on it. It does not lead back to the server's. The address of a
// removed database therefore also opens the next one of the same name on that server.
func UserPassword(serverPassword, database string) string {
	mac := hmac.New(sha256.New, []byte(serverPassword))
	mac.Write([]byte("the user of " + database))
	return hex.EncodeToString(mac.Sum(nil)[:24])
}

// PublicWarning says that a server has the public password, and how to end that.
// The server is not given a new one, because every running environment holds the
// old one in its settings. Until the user removes the server with the command in
// the warning, every application on it is an administrator, and can also change
// which checkout a branch belongs to.
func PublicWarning(engine, containerName string) string {
	return fmt.Sprintf("the %s server %s was started by an older af, with a password that is public. "+
		"Other containers can read and change every store on it until you make it new: %s",
		engine, containerName, makeNew(containerName))
}

// EngineWarning says that a ClickHouse server has no limit on the kinds of table.
// The limit is read when a server starts, so it needs a new one.
func EngineWarning(containerName string) string {
	return fmt.Sprintf("the ClickHouse server %s was started by an older af, without a limit on the kinds of table. "+
		"An application can write into another store on it until you make it new: %s",
		containerName, makeNew(containerName))
}

func makeNew(containerName string) string {
	return fmt.Sprintf("run 'docker rm -fv %s', then 'af golden refresh' and 'af up' in every project that uses it. "+
		"All stores and masked copies on it are lost, for every project on this machine.", containerName)
}

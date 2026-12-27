package pgurl

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

const goldenLifetime = 60 * 24 * time.Hour

// The verifier's public key travels with its report. Authenticate the record
// independently, including the database OID, which survives publication by
// rename but changes when a database is replaced under the same name.
func (p *Provider) goldenSeal(oid uint32, m meta) string {
	if p.password() == "" || m.Attestation == "" {
		return ""
	}
	m.Seal = ""
	data, err := json.Marshal(struct {
		OID    uint32
		Record meta
	}{oid, m})
	if err != nil {
		return ""
	}
	derive := hmac.New(sha256.New, []byte(p.password()))
	derive.Write([]byte("antifailure-pgurl-golden-v1"))
	mac := hmac.New(sha256.New, derive.Sum(nil))
	mac.Write(data)
	return hex.EncodeToString(mac.Sum(nil))
}

func (p *Provider) sealStatus(r row) (bool, string) {
	if r.meta.Seal == "" && r.meta.Attestation != "" {
		return false, "This copy was made by an older version."
	}
	age := p.clock.Now().Sub(r.meta.CreatedAt)
	if !r.sealed || r.name != goldenPrefix+r.meta.Version || age < 0 || r.meta.Seal == "" ||
		!hmac.Equal([]byte(r.meta.Seal), []byte(p.goldenSeal(r.oid, r.meta))) {
		return false, "The scan for masked copy {version} could not be verified."
	}
	if age >= goldenLifetime {
		return false, "The scan for masked copy {version} has expired."
	}
	return true, ""
}

// RefreshRequired gives selection and direct verification the same recovery step.
func RefreshRequired(version, reason string) error {
	err := aferrors.Coded(aferrors.AFMSK001, "version", version)
	err.Entry.Message = reason
	err.Entry.NextStep = "Run af golden refresh."
	return fmt.Errorf("%w %s", err, err.NextStep())
}

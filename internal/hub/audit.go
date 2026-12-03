package hub

import (
	"time"

	"github.com/digiogithub/agentd/internal/auditlog"
)

// AuditFileName is the hub audit log in the state dir.
const AuditFileName = "audit.log"

// auditLog is the hash-chained audit trail (design §14), see internal/auditlog.
type auditLog = auditlog.Log

func openAudit(path string, maxBytes int64, now func() time.Time) *auditLog {
	return auditlog.Open(path, maxBytes, now)
}

// VerifyAudit checks the hash chain of a hub audit log and returns its entry count.
func VerifyAudit(path string) (int, error) { return auditlog.Verify(path) }

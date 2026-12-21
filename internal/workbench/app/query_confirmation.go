package app

import sharedsql "github.com/l3aro/perk-workbench/internal/sql"

type queryConfirmation struct {
	dialog    *confirmationDialog
	statement string
}

func newQueryConfirmation(statement string) *queryConfirmation {
	return &queryConfirmation{dialog: yesNoConfirmation("Run destructive SQL?", statement, "run"), statement: statement}
}

// queryRequiresConfirmation checks the open service's own statement rules
// when it supplies them, and falls back to the SQL keyword check otherwise.
func (m Model) queryRequiresConfirmation(statement string) bool {
	if provider, ok := m.Database.(sharedsql.QueryConfirmationProvider); ok {
		if required, decided := provider.RequiresQueryConfirmation(statement); decided {
			return required
		}
	}
	return requiresQueryConfirmation(statement)
}

func requiresQueryConfirmation(statement string) bool {
	switch statementKeyword(statement) {
	case "ALTER", "ANALYZE", "BEGIN", "COMMIT", "CREATE", "DELETE", "DROP", "END", "REINDEX", "RELEASE", "RENAME", "ROLLBACK", "SAVEPOINT", "START", "TRUNCATE", "UPDATE", "VACUUM":
		return true
	default:
		return false
	}
}

package sql

// QueryConfirmationProvider is the optional service interface implemented by
// drivers whose query language is not SQL. RequiresQueryConfirmation reports
// whether one statement modifies data and must be confirmed before execution;
// ok is false when the service defers to the workbench's SQL keyword check.
type QueryConfirmationProvider interface {
	RequiresQueryConfirmation(statement string) (required bool, ok bool)
}

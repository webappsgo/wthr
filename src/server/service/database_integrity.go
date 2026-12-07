package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

var ErrDatabaseIntegrity = errors.New("database integrity check failed")

var databaseAnomalyAlertMu sync.Mutex
var databaseAnomalyAlertLast = map[string]time.Time{}

var declaredTablePattern = regexp.MustCompile(`(?is)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)\s*\(`)
var declaredColumnPattern = regexp.MustCompile(`^([a-zA-Z_][a-zA-Z0-9_]*)\s+`)

func CheckDatabaseIntegrity(ctx context.Context, store *database.Store) error {
	if store == nil {
		return errors.New("database unavailable")
	}
	if store.InMaintenance() {
		return fmt.Errorf("%w: database is already in maintenance mode", ErrDatabaseIntegrity)
	}
	switch strings.ToLower(store.Dialect()) {
	case "sqlite":
		var result string
		if err := store.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(result), "ok") {
			return fmt.Errorf("%w: integrity_check returned an error", ErrDatabaseIntegrity)
		}
		rows, err := store.QueryContext(ctx, `PRAGMA foreign_key_check`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		if rows.Next() {
			return fmt.Errorf("%w: foreign_key_check returned a row", ErrDatabaseIntegrity)
		}
		return rows.Err()
	case "mysql", "mariadb":
		rows, err := store.QueryContext(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE() AND table_type='BASE TABLE' ORDER BY table_name`)
		if err != nil {
			return err
		}
		tables := []string{}
		for rows.Next() {
			var table string
			if err := rows.Scan(&table); err != nil {
				_ = rows.Close()
				return err
			}
			tables = append(tables, table)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		for _, table := range tables {
			query := "CHECK TABLE `" + strings.ReplaceAll(table, "`", "``") + "`"
			checkRows, err := store.QueryContext(ctx, query)
			if err != nil {
				return err
			}
			for checkRows.Next() {
				var tableName, operation, messageType, message string
				if err := checkRows.Scan(&tableName, &operation, &messageType, &message); err != nil {
					_ = checkRows.Close()
					return err
				}
				if !strings.EqualFold(messageType, "status") || !strings.EqualFold(message, "OK") {
					_ = checkRows.Close()
					return fmt.Errorf("%w: CHECK TABLE reported a non-OK result", ErrDatabaseIntegrity)
				}
			}
			if err := checkRows.Err(); err != nil {
				_ = checkRows.Close()
				return err
			}
			_ = checkRows.Close()
		}
		return nil
	case "mssql":
		db := store.DB()
		if db == nil {
			return errors.New("database unavailable")
		}
		rows, err := db.QueryContext(ctx, `DBCC CHECKDB WITH NO_INFOMSGS`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		columns, err := rows.Columns()
		if err != nil {
			return err
		}
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if rows.Next() {
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			return fmt.Errorf("%w: DBCC CHECKDB reported a consistency issue", ErrDatabaseIntegrity)
		}
		return rows.Err()
	default:
		return nil
	}
}

func RunDatabaseIntegrityChecks(ctx context.Context, usersDB, serverDB *database.Store) error {
	for name, store := range map[string]*database.Store{"users": usersDB, "server": serverDB} {
		if store == nil {
			continue
		}
		checkErr := CheckDatabaseIntegrity(ctx, store)
		if checkErr == nil {
			schema, prefix := database.ServerSchema, ""
			if name == "users" {
				schema = database.UsersSchema
			}
			if !store.IsSQLite() {
				if name == "users" {
					prefix = "usr_"
				} else {
					prefix = "srv_"
				}
			}
			checkErr = checkRequiredSchema(ctx, store, schema, prefix)
		}
		if checkErr != nil {
			err := checkErr
			isAnomaly := errors.Is(err, ErrDatabaseIntegrity) || database.IsDatabaseAnomalyError(err, store.Dialect())
			if !isAnomaly {
				return err
			}
			serverUnavailable := serverDB == nil || serverDB.InMaintenance()
			if serverDB != nil && !serverDB.InMaintenance() {
				_ = (&model.SettingsModel{Store: serverDB}).SetBool("maintenance.mode", true)
			}
			var recordErr error
			if !serverUnavailable && usersDB != nil {
				var existing string
				lookupErr := serverDB.QueryRowContext(ctx, `SELECT id FROM compliance_breaches WHERE type='database_anomaly' AND status!='resolved' LIMIT 1`).Scan(&existing)
				if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
					recordErr = lookupErr
				} else if errors.Is(lookupErr, sql.ErrNoRows) {
					_, recordErr = RecordAutomatedBreach(ctx, usersDB, serverDB, AutomatedBreachInput{Trigger: "database_anomaly", Severity: "critical", Type: "database_anomaly", Summary: "A scheduled database integrity check failed", Description: "The scheduled integrity or foreign-key check found an invalid database state. The affected database was placed into maintenance mode.", AffectedData: []string{}, AffectedScope: name + " database", AutoActions: "Affected database writes rejected; application maintenance mode enabled."})
				}
			}
			store.EnterMaintenance()
			if recordErr != nil || serverUnavailable {
				alertDatabaseAnomalyFallback(usersDB, serverDB, name)
			}
			if recordErr != nil {
				return fmt.Errorf("%s database integrity failed and breach recording failed", name)
			}
			return fmt.Errorf("%s database integrity check failed", name)
		}
	}
	return nil
}

func checkRequiredSchema(ctx context.Context, store *database.Store, ddl, prefix string) error {
	schema := regexp.MustCompile(`(?m)--[^\n]*`).ReplaceAllString(ddl, "")
	for _, match := range declaredTablePattern.FindAllStringSubmatchIndex(schema, -1) {
		table := schema[match[2]:match[3]]
		open := match[1] - 1
		depth, quote := 1, false
		start, end := open+1, -1
		columns := map[string]struct{}{}
		for i := start; i < len(schema); i++ {
			ch := schema[i]
			if ch == '\'' {
				if quote && i+1 < len(schema) && schema[i+1] == '\'' {
					i++
					continue
				}
				quote = !quote
				continue
			}
			if quote {
				continue
			}
			switch ch {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					end = i
				}
			case ',':
				if depth == 1 {
					addDeclaredColumn(columns, schema[start:i])
					start = i + 1
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return errors.New("declared schema definition is incomplete")
		}
		addDeclaredColumn(columns, schema[start:end])
		physicalTable := prefix + table
		query := `PRAGMA table_info("` + physicalTable + `")`
		if !store.IsSQLite() {
			query = `SELECT column_name FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=?`
			switch strings.ToLower(store.Dialect()) {
			case "mysql", "mariadb":
				query = `SELECT column_name FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=?`
			case "mssql":
				query = `SELECT COLUMN_NAME FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_SCHEMA=SCHEMA_NAME() AND TABLE_NAME=?`
			}
		}
		var rows *sql.Rows
		var err error
		if store.IsSQLite() {
			rows, err = store.QueryContext(ctx, query)
		} else {
			rows, err = store.QueryContext(ctx, query, physicalTable)
		}
		if err != nil {
			return err
		}
		found := map[string]struct{}{}
		for rows.Next() {
			var column string
			if store.IsSQLite() {
				var cid, notNull, primary int
				var dataType string
				var defaultValue sql.NullString
				if err := rows.Scan(&cid, &column, &dataType, &notNull, &defaultValue, &primary); err != nil {
					_ = rows.Close()
					return err
				}
			} else if err := rows.Scan(&column); err != nil {
				_ = rows.Close()
				return err
			}
			found[strings.ToLower(column)] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		if len(found) == 0 {
			return fmt.Errorf("%w: required schema table is missing", ErrDatabaseIntegrity)
		}
		for column := range columns {
			if _, ok := found[strings.ToLower(column)]; !ok {
				return fmt.Errorf("%w: required schema column is missing", ErrDatabaseIntegrity)
			}
		}
	}
	return nil
}

func addDeclaredColumn(columns map[string]struct{}, definition string) {
	match := declaredColumnPattern.FindStringSubmatch(strings.TrimSpace(definition))
	if len(match) != 2 {
		return
	}
	switch strings.ToUpper(match[1]) {
	case "CONSTRAINT", "PRIMARY", "UNIQUE", "FOREIGN", "CHECK":
		return
	}
	columns[strings.ToLower(match[1])] = struct{}{}
}

func alertDatabaseAnomalyFallback(usersDB, serverDB *database.Store, databaseName string) {
	now := time.Now().UTC()
	databaseAnomalyAlertMu.Lock()
	previous := databaseAnomalyAlertLast[databaseName]
	if !previous.IsZero() && now.Sub(previous) < 5*time.Minute {
		databaseAnomalyAlertMu.Unlock()
		return
	}
	databaseAnomalyAlertLast[databaseName] = now
	databaseAnomalyAlertMu.Unlock()
	util.LogWarn("security alert attempted trigger=database_anomaly database=%s durable_record=false", databaseName)
	if usersDB == nil {
		return
	}
	admins, err := (&model.AdminModel{Store: usersDB}).GetAll()
	if err != nil {
		return
	}
	smtp := SharedSMTPService(serverDB)
	if smtp == nil || !smtp.IsEnabled() {
		return
	}
	subject := fmt.Sprintf("Critical database anomaly: %s", databaseName)
	body := fmt.Sprintf("A database integrity anomaly was detected for the %s database at %s. The database is in maintenance mode. The primary incident store is unavailable, so a durable compliance incident could not be recorded. Review service security logs after recovery.\n\n%s", databaseName, now.Format(time.RFC3339), util.ProjectName)
	for _, admin := range admins {
		if admin.IsActive && strings.TrimSpace(admin.Email) != "" {
			_ = smtp.SendEmail(admin.Email, subject, body)
		}
	}
}

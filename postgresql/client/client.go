package client

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"sync"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

type Client struct {
	host               string
	port               int
	defaultDatabase    string
	username           string
	password           string
	maxOpenConnections int
	maxIdleConnections int
	conns              map[string]*sql.DB
	mu                 sync.Mutex
}
type DatabaseNotExistError struct {
	Database string
}

func (e *DatabaseNotExistError) Error() string {
	return fmt.Sprintf("database %s does not exist", e.Database)
}

func NewClient(host string, port int, defaultDatabase string, username string, password string, maxOpenConnections int, maxIdleConnections int) (*Client, error) {
	c := &Client{
		host:               host,
		port:               port,
		defaultDatabase:    defaultDatabase,
		username:           username,
		password:           password,
		maxOpenConnections: maxOpenConnections,
		maxIdleConnections: maxIdleConnections,
		conns:              make(map[string]*sql.DB),
	}
	return c, nil
}

func (c *Client) GetConn(database string) (*sql.DB, error) {
	if database == "" {
		database = c.defaultDatabase
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	conn, exists := c.conns[database]
	if exists {
		return conn, nil
	}
	conn, err := sql.Open("postgres", fmt.Sprintf("postgres://%s:%s@%s:%d/%s", c.username, c.password, c.host, c.port, database))
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(c.maxOpenConnections)
	conn.SetMaxIdleConns(c.maxIdleConnections)
	// Verify database exists
	err = conn.Ping()
	if err != nil {
		return nil, &DatabaseNotExistError{Database: database}
	}
	c.conns[database] = conn
	return conn, nil
}

func (c *Client) QueryRow(ctx context.Context, database string, queryTemplate string, args ...any) (string, *sql.Row, error) {
	query := fmt.Sprintf(queryTemplate, args...)
	conn, err := c.GetConn(database)
	if err != nil {
		return query, nil, err
	}
	var stats = conn.Stats()
	tflog.Error(ctx, "PostgreSQL Stats:", map[string]any{"InUse": stats.InUse, "Idle": stats.Idle, "Open": stats.OpenConnections})
	tflog.Info(ctx, "PostgreSQL SQL:", map[string]any{"SQL": query})
	return query, conn.QueryRowContext(ctx, query), nil
}

func (c *Client) Query(ctx context.Context, database string, queryTemplate string, args ...any) (string, *sql.Rows, error) {
	query := fmt.Sprintf(queryTemplate, args...)
	conn, err := c.GetConn(database)
	if err != nil {
		return query, nil, err
	}
	var stats = conn.Stats()
	tflog.Error(ctx, "PostgreSQL Stats:", map[string]any{"InUse": stats.InUse, "Idle": stats.Idle, "Open": stats.OpenConnections})
	tflog.Info(ctx, "PostgreSQL SQL:", map[string]any{"SQL": query})
	rows, err := conn.QueryContext(ctx, query)
	return query, rows, err
}

func (c *Client) Exec(ctx context.Context, database string, resourceLockName string, queryTemplate string, args ...any) (string, sql.Result, error) {
	query := fmt.Sprintf(queryTemplate, args...)
	conn, err := c.GetConn(database)
	if err != nil {
		return query, nil, err
	}
	// Obtain lock
	var tx *sql.Tx = nil
	if resourceLockName != "" {
		h := fnv.New64a()
		h.Write([]byte(resourceLockName))
		var resourceLockId = int64(h.Sum64())
		tx, err = conn.BeginTx(ctx, nil)
		defer tx.Rollback()
		if err != nil {
			return query, nil, err
		}
		lockQuery := fmt.Sprintf("SELECT pg_advisory_xact_lock(%d)", resourceLockId)
		tflog.Info(ctx, "PostgreSQL SQL:", map[string]any{"SQL": lockQuery})
		_, err = tx.ExecContext(ctx, lockQuery)
		if err != nil {
			return lockQuery, nil, err
		}
	}
	var stats = conn.Stats()
	tflog.Error(ctx, "PostgreSQL Stats:", map[string]any{"InUse": stats.InUse, "Idle": stats.Idle, "Open": stats.OpenConnections})
	tflog.Info(ctx, "PostgreSQL SQL:", map[string]any{"SQL": query})
	var result sql.Result
	if tx != nil {
		result, err = tx.ExecContext(ctx, query)
		if err != nil {
			return query, nil, err
		}
		err = tx.Commit()
	} else {
		result, err = conn.ExecContext(ctx, query)
	}
	return query, result, err
}

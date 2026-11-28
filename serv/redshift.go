package serv

import (
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Redshift exposes the PostgreSQL wire protocol but uses its own SQL dialect.
func initRedshift(conf *Config) (*dbConf, error) {
	dsn := strings.TrimSpace(conf.DB.ConnString)
	u, err := url.Parse(dsn)
	if err != nil || u.Hostname() == "" || u.Path == "" || u.Path == "/" ||
		(u.Scheme != "redshift" && u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return nil, fmt.Errorf("redshift requires connection_string: redshift://user:password@host:5439/database")
	}
	u.Scheme = "postgresql"
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), "5439")
	}
	q := u.Query()
	if q.Get("sslmode") == "" {
		q.Set("sslmode", "verify-full")
	}
	u.RawQuery = q.Encode()
	config, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, fmt.Errorf("redshift connection_string could not be read: %w", err)
	}
	if conf.DB.User != "" {
		config.User = conf.DB.User
	}
	if conf.DB.Password != "" {
		config.Password = conf.DB.Password
	}
	config.DefaultQueryExecMode = pgx.QueryExecModeExec
	return &dbConf{driverName: "redshift", connector: stdlib.GetConnector(*config)}, nil
}

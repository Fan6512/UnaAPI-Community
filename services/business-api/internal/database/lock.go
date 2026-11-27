// 本文件借鉴 NewAPI model/locking.go 的事务锁意图，使用 database/sql 方言实现。
package database

import (
	"database/sql"
	"strings"
)

type Dialect string

const (
	DialectMySQL  Dialect = "mysql"
	DialectSQLite Dialect = "sqlite"
)

// ForUpdateSuffix 返回 database/sql 查询需要的锁后缀。
// SQLite 不支持 FOR UPDATE，必须依赖其单写者模型和版本 CAS，而不是发送非法 SQL。
func ForUpdateSuffix(dialect Dialect) string {
	if strings.EqualFold(string(dialect), string(DialectSQLite)) {
		return ""
	}
	return " FOR UPDATE"
}

// QueryForUpdate 仅用于拼接受控的固定 SQL 片段，不接受用户输入。
func QueryForUpdate(base string, dialect Dialect) string {
	return strings.TrimSpace(base) + ForUpdateSuffix(dialect)
}

// EnsureTx 保留一个轻量的事务边界校验，避免 nil Tx 被静默使用。
func EnsureTx(tx *sql.Tx) error {
	if tx == nil {
		return sql.ErrTxDone
	}
	return nil
}

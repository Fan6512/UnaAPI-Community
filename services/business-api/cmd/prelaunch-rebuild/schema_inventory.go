package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
)

// Each query is sorted and limited to structural metadata. Length-prefixing each
// field avoids ambiguity between NULL, empty strings and delimiter characters.
var structuralInventoryQueries = []string{
	`SELECT table_name,table_type,COALESCE(engine,''),COALESCE(table_collation,'')
	 FROM information_schema.tables WHERE table_schema=DATABASE() ORDER BY table_name`,
	`SELECT table_name,column_name,ordinal_position,column_type,is_nullable,
	 COALESCE(column_default,''),IF(column_default IS NULL,'NULL','VALUE'),extra,
	 COALESCE(character_set_name,''),COALESCE(collation_name,''),generation_expression
	 FROM information_schema.columns WHERE table_schema=DATABASE() ORDER BY table_name,ordinal_position`,
	`SELECT table_name,index_name,non_unique,seq_in_index,COALESCE(column_name,''),
	 COALESCE(expression,''),COALESCE(sub_part,-1),index_type,is_visible,COALESCE(collation,'')
	 FROM information_schema.statistics WHERE table_schema=DATABASE() ORDER BY table_name,index_name,seq_in_index`,
	`SELECT table_name,constraint_name,constraint_type,enforced FROM information_schema.table_constraints
	 WHERE table_schema=DATABASE() ORDER BY table_name,constraint_name`,
	`SELECT table_name,constraint_name,ordinal_position,COALESCE(column_name,''),
	 COALESCE(referenced_table_schema,''),COALESCE(referenced_table_name,''),COALESCE(referenced_column_name,'')
	 FROM information_schema.key_column_usage WHERE table_schema=DATABASE() ORDER BY table_name,constraint_name,ordinal_position`,
	`SELECT table_name,constraint_name,unique_constraint_name,update_rule,delete_rule,match_option
	 FROM information_schema.referential_constraints WHERE constraint_schema=DATABASE() ORDER BY table_name,constraint_name`,
	`SELECT tc.table_name,cc.constraint_name,cc.check_clause
	 FROM information_schema.check_constraints cc JOIN information_schema.table_constraints tc
	 ON tc.constraint_schema=cc.constraint_schema AND tc.constraint_name=cc.constraint_name
	 WHERE tc.constraint_schema=DATABASE() AND tc.constraint_type='CHECK' ORDER BY tc.table_name,cc.constraint_name`,
}

func structuralInventorySHA(ctx context.Context, tx *sql.Tx) (string, error) {
	h := sha256.New()
	for section, query := range structuralInventoryQueries {
		fmt.Fprintf(h, "section:%d\n", section)
		rows, err := tx.QueryContext(ctx, query)
		if err != nil {
			return "", errors.New("read structural inventory")
		}
		columns, err := rows.Columns()
		if err != nil {
			rows.Close()
			return "", errors.New("read structural inventory columns")
		}
		for rows.Next() {
			values := make([]sql.NullString, len(columns))
			args := make([]any, len(columns))
			for i := range values {
				args[i] = &values[i]
			}
			if err := rows.Scan(args...); err != nil {
				rows.Close()
				return "", errors.New("scan structural inventory")
			}
			writeInventoryRow(h, values)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return "", errors.New("read structural inventory rows")
		}
		rows.Close()
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeInventoryRow(h hash.Hash, values []sql.NullString) {
	for _, value := range values {
		if !value.Valid {
			h.Write([]byte("N;"))
			continue
		}
		fmt.Fprintf(h, "S%d:%s;", len(value.String), value.String)
	}
	h.Write([]byte("\n"))
}

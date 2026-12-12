package rule

import (
	"encoding/json"
	"slices"
)

// OperatorDoc describes the comparison between two operands.
type OperatorDoc struct {
	Name string `json:"name"`
	Doc  string `json:"doc"`
}

// OperatorDocs lists comparisons in the parser's order.
func OperatorDocs() []OperatorDoc {
	docs := make([]OperatorDoc, len(operators))
	for i, op := range operators {
		docs[i] = OperatorDoc{op.name, op.doc}
	}
	return docs
}

// OperandDoc describes the JSON value under a single operand key.
type OperandDoc struct {
	Name   string
	Doc    string
	Schema json.RawMessage
}

// OperandDocs snapshots even the nested maps so callers cannot change the parser's schemas.
func OperandDocs() []OperandDoc {
	docs := make([]OperandDoc, len(operandKinds))
	for i, kind := range operandKinds {
		schema, err := json.Marshal(kind.schema)
		if err != nil {
			panic("invalid schema for " + kind.name + ": " + err.Error())
		}
		docs[i] = OperandDoc{kind.name, kind.doc, schema}
	}
	return docs
}

// FieldEndpoints lists the allowed prefixes of company field paths.
func FieldEndpoints() []string { return slices.Clone(fieldEndpoints) }

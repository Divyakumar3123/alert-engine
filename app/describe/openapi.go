package describe

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

const version = "3.1.0"

var info = obj{
	"title": "Market alert engine", "version": "1.0.0",
	"description": "Public JSON API. Choose a user_id to group rules and alerts. Times are RFC 3339 in UTC. Backtests return trading dates.",
}

func openAPI(cat catalog) obj {
	paths := obj{}
	for _, e := range slices.Concat(ruleEndpoints(), eventEndpoints(), discoveryEndpoints(cat)) {
		if paths[e.path] == nil {
			paths[e.path] = obj{}
		}
		paths[e.path].(obj)[e.method] = e.operation()
	}
	return obj{
		"openapi": version, "info": info, "paths": paths,
		"components": obj{
			"schemas": schemas(cat),
			"responses": obj{"Error": obj{
				"description": "The request failed. For invalid input, fix the indicated field.",
				"content":     content(ref("Error"), obj{"error": "condition.all: must hold at least one condition"}),
			}},
		},
	}
}

type endpoint struct {
	method, path, id string
	description      string
	query            obj
	body, request    obj
	code             string
	response         obj
	example          any
	errors           []string
}

func (e endpoint) operation() obj {
	responses := obj{"default": obj{"$ref": "#/components/responses/Error"}}
	for _, code := range e.errors {
		responses[code] = responses["default"]
	}
	if e.code == "204" {
		responses[e.code] = obj{"description": "Rule deleted. The response body is empty."}
	} else {
		responses[e.code] = obj{"description": "Success", "content": content(e.response, e.example)}
	}
	params, target := e.parameters()
	op := obj{
		"operationId": e.id, "description": e.description, "responses": responses,
		"x-example-request": strings.ToUpper(e.method) + " " + target,
	}
	if len(params) > 0 {
		op["parameters"] = params
	}
	if e.body != nil {
		op["requestBody"] = obj{"required": true, "content": content(e.body, e.request)}
	}
	return op
}

func content(schema obj, example any) obj {
	return obj{"application/json": obj{"schema": schema, "example": example}}
}

// Derive the example URL from the same parameter examples used by clients.
func (e endpoint) parameters() ([]obj, string) {
	var params []obj
	target := e.path
	for _, p := range []obj{
		{"name": "user_id", "in": "path", "required": true, "example": "trader",
			"schema": obj{"type": "string", "minLength": 1, "maxLength": 200}, "description": "A user name of up to 200 bytes. URL-encode it as one path segment."},
		{"name": "rule_id", "in": "path", "required": true, "example": "r2", "schema": text},
	} {
		placeholder := "{" + p["name"].(string) + "}"
		if strings.Contains(target, placeholder) {
			params = append(params, p)
			target = strings.Replace(target, placeholder, url.PathEscape(p["example"].(string)), 1)
		}
	}
	if e.query != nil {
		params = append(params, e.query)
		target += "?" + e.query["name"].(string) + "=" + url.QueryEscape(fmt.Sprint(e.query["example"]))
	}
	return params, target
}

package store

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

var ErrLinearIdentity = errors.New("Linear number already linked in this project")
var linearNumber = regexp.MustCompile(`(?i)^PAJ-[1-9][0-9]*$`)
var linearURL = regexp.MustCompile(`(?i)^https://linear\.app/([a-z0-9_-]+)/issue/(PAJ-[1-9][0-9]*)(?:[/?#]\S*)?$`)

// Linear URLs identify issues by workspace and number, not the editable slug.
func LinearReference(raw string) (workspace, number string) {
	if m := linearURL.FindStringSubmatch(raw); m != nil {
		return strings.ToLower(m[1]), strings.ToUpper(m[2])
	}
	if linearNumber.MatchString(raw) {
		return "", strings.ToUpper(raw)
	}
	return "", ""
}

func searchCondition(query string) (string, []any) {
	if workspace, number := LinearReference(query); number != "" {
		condition := `EXISTS (SELECT 1 FROM task_events e WHERE e.project_uuid=t.project_uuid AND e.task_uuid=t.uuid
   AND e.action='record' AND json_extract(e.changes,'$.record.to.kind')='linear'
   AND json_extract(e.changes,'$.record.to.key')=?`
		args := []any{number}
		if workspace != "" {
			condition += ` AND instr(lower(json_extract(e.changes,'$.record.to.source')),?)=1`
			args = append(args, "https://linear.app/"+workspace+"/issue/")
		}
		return condition + ")", args
	}

	// Quote each term so FTS operators and punctuation remain literal. Trigrams
	// cannot match one or two characters, so check those against the stored text.
	var terms, conditions []string
	var args []any
	for _, word := range strings.Fields(query) {
		if utf8.RuneCountInString(word) < 3 {
			conditions = append(conditions, `instr(lower(concat_ws(char(10),name,description,sources)),lower(?))>0`)
			args = append(args, word)
		} else {
			terms = append(terms, `"`+strings.ReplaceAll(word, `"`, `""`)+`"`)
		}
	}
	if len(terms) > 0 {
		conditions = append(conditions, "task_search MATCH ?")
		args = append(args, strings.Join(terms, " AND "))
	}
	return `t.uuid IN (SELECT uuid FROM task_search WHERE ` + strings.Join(conditions, " AND ") + ")", args
}

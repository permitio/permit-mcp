package tools

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// Why a write about objects in a list is refused before it is sent.
const (
	errManyMatch = inputError("Several objects at Permit fit what was sent, so nobody can say" +
		" which one this is about. Name more of what tells them apart.")
	errLongList = inputError("The list at Permit is too long to find in it what this is about, so" +
		" this cannot be planned.")
	errOddID = inputError("Write an id with 32 characters from 0 to 9 and a to f, with or without" +
		" dashes.")
)

// match looks through a list for the object that the values in Match are of, and returns nil when
// it is not there.
func (r reader) match(ctx context.Context, lookup catalog.Lookup) (map[string]any, error) {
	read, values, err := r.values(lookup, nil)
	if err == nil {
		err = r.checkNames(lookup)
	}
	if err != nil {
		return nil, err
	}
	items, all, err := r.scan(ctx, read, values)
	status, answered := errors.AsType[*permitapi.StatusError](err)
	switch {
	case answered && status.Code == http.StatusNotFound:
		// What has the list is not there, so nothing can be added to it either.
		return nil, errGone
	case err != nil:
		return nil, err
	case !all:
		return nil, errLongList
	}
	var found map[string]any
	for _, item := range items {
		object, isObject := item.(map[string]any)
		switch {
		case !isObject:
			return nil, badAnswer(read)
		case !r.matches(lookup, object):
			continue
		case found != nil:
			return nil, errManyMatch
		}
		found = object
	}
	return found, nil
}

// matches reports whether an object has the values in Match.
func (r reader) matches(lookup catalog.Lookup, object map[string]any) bool {
	for field, from := range lookup.Match {
		// The arguments always lead somewhere, if only to nothing.
		wanted, _ := r.at(from, nil)
		if source, _ := from.Split(); source == catalog.FromPath {
			if !goesBy(object, field, text(wanted)) {
				return false
			}
			continue
		}
		if (wanted != nil || slices.Contains(lookup.Exact, field)) && at(object, field) != wanted {
			return false
		}
	}
	return true
}

// checkNames returns what is wrong with the names in the path that Match looks for.
func (r reader) checkNames(lookup catalog.Lookup) error {
	for _, from := range lookup.Match {
		if source, _ := from.Split(); source != catalog.FromPath {
			continue
		}
		wanted, _ := r.at(from, nil)
		name := text(wanted)
		if name == "" {
			return errEmptyValue
		}
		// Python reads more as a number than 32 such characters, and nobody else can say which.
		if id, is := idIn(name); is {
			if _, err := hex.DecodeString(id); err != nil {
				return errOddID
			}
		}
	}
	return nil
}

// goesBy reports whether Permit takes a name in the path for an object that has its key in field.
// What can be an id is that of one object or the key of another, without the braces around it.
func goesBy(object map[string]any, field, name string) bool {
	id, is := idIn(name)
	if !is {
		return at(object, field) == name
	}
	own, _ := idIn(text(object["id"]))
	return strings.EqualFold(own, id) || at(object, field) == strings.Trim(name, "{}")
}

// newMember returns the user in the path, for whom a group is looked up that has no such member.
// Permit has an empty list also for a group that is not there.
func (r reader) newMember(ctx context.Context) (map[string]any, error) {
	if _, err := r.one(ctx, "get_direct_group"); err != nil {
		return nil, err
	}
	user, err := r.one(ctx, "get_user")
	if err == nil && (user["id"] == nil || user["key"] == nil) {
		err = badAnswer(r.write)
	}
	return map[string]any{"id": user["id"], "key": user["key"]}, err
}

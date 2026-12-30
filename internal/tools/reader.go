package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// maxPages is how many pages of a list a plan looks through.
const maxPages = 10

// readEnvironment is the read that says whether there is such an environment.
const readEnvironment = "get_environment"

const errNoInstance = inputError(
	"The subject or the object does not exist, and then Permit refuses" +
		" the whole call.",
)

const errGroupID = inputError("Name the group in group_instance_key as type:key. Permit lists" +
	" nothing for the id of a group or of its type, so a plan would not see what is there.")

// maxWeight is how much all answers for one plan may weigh together, or those after one write.
// Up to maxReads come at once, and one of 4 MiB can take 200 MiB of memory once it is decoded.
const maxWeight = 128 << 20

// weightOfValue and weightOfObject are how many bytes a value in a list or an object takes in
// memory beside its text, and an object beside its values. Both are rather too high.
const weightOfValue, weightOfObject = 40, 300

const errLongAnswer = inputError("What Permit answers about this is too long to be read, so it" +
	" cannot be planned. When it is about many objects, try fewer at a time.")

const errManyTenants = inputError("The key of this tenant is a part of the keys and names of so" +
	" many others that it cannot be found among them, so this cannot be planned.")

const errManyMembers = inputError("The key of this user is a part of the keys, names and" +
	" addresses of so many members of the tenant that they cannot be found among them, so this" +
	" cannot be planned.")

// dataPaths returns the paths of the free data of customers among the Fields of an entry, which are
// those that end in "*".
func dataPaths(fields []string) []string {
	var paths []string
	for _, field := range fields {
		if path, isData := strings.CutSuffix(field, ".*"); isData {
			paths = append(paths, path)
		}
	}
	return paths
}

// objects are what a From can lead into beside the body, by its first name.
type objects map[string]map[string]any

// reader sends the reads that say what a write would do.
type reader struct {
	catalog   *catalog.Catalog
	session   *permitapi.Session
	write     catalog.Operation
	arguments map[string]any
	// weighed is what the answers so far weigh together. The copies of a reader share it.
	weighed *atomic.Int64
}

// newReader returns a reader for one plan, or for what follows one write.
func newReader(
	c *call, session *permitapi.Session, write catalog.Operation, arguments map[string]any,
) reader {
	return reader{c.registry.deps.Catalog, session, write, arguments, new(atomic.Int64)}
}

// object returns the object that the write is about as Permit has it, or nil when there is none.
func (r reader) object(ctx context.Context) (map[string]any, error) {
	lookup, err := r.lookup()
	if err != nil {
		return nil, err
	}
	if lookup.Match != nil {
		return r.match(ctx, lookup)
	}
	read, values, err := r.values(lookup, nil)
	if err != nil {
		return nil, err
	}
	value, items, counts, err := r.ask(ctx, read, values)
	status, answered := errors.AsType[*permitapi.StatusError](err)
	switch {
	case answered && status.Code == http.StatusNotFound:
		if r.write.ID == bulkUnassign && values["resource_instance"] != nil {
			// The write looks for the instance as this list does, and does not skip the item.
			if _, err = r.one(ctx, readEnvironment); err == nil {
				err = errNoSuchInstance
			}
			return nil, err
		}
		return nil, nil
	case err != nil:
		return nil, err
	case read.ID == "get_tenant":
		// It can answer from a cache that is a week old, and a list does not.
		items, err = r.among(ctx, "list_tenants", value, values["tenant_id"], errManyTenants)
	case r.write.ID == "delete_tenant_user" && read.ID == "get_user":
		// The answer has all tenants of the user, and an item of the list the one that they leave.
		items, err = r.among(ctx, "list_tenant_users", value, values["user_id"], errManyMembers)
	case read.ID == "list_relationship_tuples" && len(items) == 0 &&
		r.write.Change.Kind == catalog.KindDelete:
		items, counts, err = r.relationship(ctx, read, values)
	case read.List == catalog.ListNone:
		items = []any{value}
	}
	if err != nil {
		return nil, err
	}
	_, more := counted(read, items, counts)
	if more && lookup.Exact != nil {
		// Those that Exact leaves out can fill this page, before the one that is meant.
		var all bool
		if items, all, err = r.scan(ctx, read, values); err != nil {
			return nil, err
		}
		more = !all
	}
	var found map[string]any
	for _, item := range items {
		object, isObject := item.(map[string]any)
		switch {
		case !isObject:
			return nil, badAnswer(read)
		case slices.ContainsFunc(lookup.Exact, func(name string) bool {
			return values[name] == nil && object[name] != nil
		}):
			continue
		case found != nil:
			return nil, errAmbiguous
		}
		found = object
	}
	// The one that is meant can also be among those that are not on this page.
	if more {
		return nil, errAmbiguous
	}
	return found, nil
}

// relationship looks for a relationship again, by the ids of its two instances. One can have the id
// of a resource type in its names where an instance has the key, or the other way round. Permit
// deletes it by either name, and a list finds it by the one that it has.
func (r reader) relationship(
	ctx context.Context, read catalog.Operation, values map[string]any,
) (items []any, counts map[string]any, err error) {
	for _, name := range []string{"subject", "object"} {
		var instance map[string]any
		instance, err = r.called(ctx, "get_resource_instance",
			map[string]any{"instance_id": values[name]})
		if err != nil {
			return nil, nil, err
		}
		if instance == nil {
			return nil, nil, errNoInstance
		}
		if text(instance["id"]) == "" {
			// Without a value the filter would match every relationship.
			return nil, nil, badAnswer(r.write)
		}
		values[name] = instance["id"]
	}
	_, items, counts, err = r.ask(ctx, read, values)
	return items, counts, err
}

// called returns the object that a read finds by names, which are the values of its parameters, or
// nil when there is none. The other parameters are among the arguments.
func (r reader) called(
	ctx context.Context, read string, names map[string]any,
) (map[string]any, error) {
	write := *r.write.Change
	write.Before = catalog.Lookup{Read: read, With: map[string]any{}}
	for parameter := range names {
		write.Before.With[parameter] = catalog.From(catalog.FromBody + "." + parameter)
	}
	r.write.Change = &write
	return r.forItem(names).object(ctx)
}

// among returns the tenant or user that a read answered with, as the list of the read with the id
// list has them, or nothing when they are not in it. name is what the write calls them: their id,
// or their key, which another one can have by now. tooMany says that there are too many like them.
func (r reader) among(
	ctx context.Context, list string, value, name any, tooMany error,
) (found []any, err error) {
	known, _ := value.(map[string]any)
	id, _ := known["id"].(string)
	read, values, err := r.values(catalog.Lookup{
		Read: list, With: map[string]any{"search": catalog.From("before.key")},
	}, objects{catalog.FromBefore: known})
	if err != nil {
		return nil, err
	}
	items, all, err := r.scan(ctx, read, values)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if object, _ := item.(map[string]any); object["id"] == id ||
			object["key"] == name {
			found = append(found, item)
		}
	}
	if len(found) == 0 && !all {
		return nil, tooMany
	}
	return found, nil
}

// named returns the body of replace_resource with the names that Permit gives the type: the key in
// the path when there is no such type yet, and then also a urn when the body has none. A type that
// is there keeps its urn, but a null makes a new one in place of it.
func (r reader) named(ctx context.Context, before, body map[string]any) (map[string]any, error) {
	key := text(r.arguments["resource_id"])
	named := maps.Clone(body)
	if before == nil {
		named["key"] = key
	}
	if urn, isSent := named["urn"]; urn != nil || before != nil && !isSent {
		return named, nil
	}
	project, err := r.one(ctx, "get_project")
	if err != nil {
		return nil, err
	}
	namespace, chosen := project["urn_namespace"].(string)
	if !chosen {
		organization, err := r.one(ctx, "get_active_organization")
		if err != nil {
			return nil, err
		}
		if organization["key"] == nil || project["key"] == nil {
			return nil, badAnswer(r.write)
		}
		namespace = text(organization["key"]) + ":" + text(project["key"])
	}
	named["urn"] = "prn:" + strings.Trim(namespace, ":") + ":" + key
	return named, nil
}

// one returns the object that a read answers with. Its parameters are among the arguments.
func (r reader) one(ctx context.Context, id string) (map[string]any, error) {
	read, values, err := r.values(catalog.Lookup{Read: id}, nil)
	if err != nil {
		return nil, err
	}
	value, _, _, err := r.ask(ctx, read, values)
	object, _ := value.(map[string]any)
	return object, err
}

// scan returns the items on the first maxPages pages of a list, and whether those are all.
func (r reader) scan(ctx context.Context, read catalog.Operation, values map[string]any) (
	items []any, all bool, err error,
) {
	seen := map[string]bool{}
	all = true
	for number := range maxPages {
		values[pageParameter] = json.Number(strconv.Itoa(number + 1))
		_, page, counts, err := r.ask(ctx, read, values)
		if err != nil {
			return nil, false, err
		}
		for _, item := range page {
			object, _ := item.(map[string]any)
			id := text(object["id"])
			if id != "" && seen[id] {
				// The order was another one for this page, so an item can be on none of them.
				all = false
				continue
			}
			seen[id] = true
			items = append(items, item)
		}
		if len(page) < maxPageSize {
			// Permit can count more than it has on its pages.
			total, _ := count(counts, "total_count")
			return items, all && total <= len(items), nil
		}
	}
	return items, false, nil
}

// along returns a list of what changes along with the object, or with a part of it.
func (r reader) along(
	ctx context.Context, along catalog.Along, things objects,
) (alongList, error) {
	read, values, err := r.values(along.Lookup, things)
	if err != nil {
		return alongList{}, err
	}
	value, items, counts, err := r.ask(ctx, read, values)
	if err != nil {
		return alongList{}, err
	}
	// The one object of such a read is all there is, so there is no total to say.
	if read.List == catalog.ListNone {
		items = []any{value}
	}
	total, more := counted(read, items, counts)
	picked, _ := newFields(r.shown(along.Lookup)).pick(items)
	items, _ = picked.([]any)
	return alongList{
		what: along.What, explains: along.Explains, items: items, total: total, more: more,
	}, nil
}

// shown returns the paths of what a plan shows of the answer to a read.
func (r reader) shown(lookup catalog.Lookup) []string {
	if lookup.Show != nil {
		return lookup.Show
	}
	read, _ := r.catalog.Operation(lookup.Read)
	return read.Fields
}

// counted returns how many items a list has in all, when that is known, and whether there are, or
// may be, more than these.
func counted(read catalog.Operation, items []any, counts map[string]any) (total *int, more bool) {
	if read.Whole {
		return new(len(items)), false
	}
	if number, ok := count(counts, "total_count"); ok {
		return &number, number > len(items)
	}
	return nil, len(items) >= maxPageSize
}

// values returns a read and the values of its parameters. A filter without a value would match
// everything, so one that has to have a value and does not is an error.
func (r reader) values(lookup catalog.Lookup, things objects) (
	read catalog.Operation, values map[string]any, err error,
) {
	// The gate of the catalog has checked that there is one.
	read, _ = r.catalog.Operation(lookup.Read)
	values = map[string]any{}
	for _, parameter := range read.Parameters {
		value, given := lookup.With[parameter.Name]
		from, isFrom := value.(catalog.From)
		switch {
		case parameter.Name == pageSizeParameter:
			value = json.Number(strconv.Itoa(maxPageSize))
		case isFrom:
			if value, err = r.at(from, things); err != nil {
				return read, nil, err
			}
			// There is no path to ask without it, and only the caller can give it.
			if value == nil && parameter.In == "path" {
				return read, nil, inputError("The arguments need " + string(from) + ".")
			}
		case !given:
			value = r.arguments[parameter.Name]
		}
		if value == "" {
			return read, nil, errEmptyValue
		}
		group, _, _ := strings.Cut(text(value), ":")
		if parameter.Name == "group_instance_key" && read.List != catalog.ListNone && isID(group) {
			return read, nil, errGroupID
		}
		if value == "me" && parameter.Name == "member_id" {
			return read, nil, errMe
		}
		if value != nil {
			values[parameter.Name] = value
		}
	}
	if len(lookup.OneOf) > 0 && !slices.ContainsFunc(lookup.OneOf,
		func(name string) bool { return values[name] != nil }) {
		return read, nil, inputError("One of these needs a value: " +
			strings.Join(lookup.OneOf, ", ") + ".")
	}
	return read, values, nil
}

// at returns the value that from leads to, or nil when the arguments have none. An object always
// has one.
func (r reader) at(from catalog.From, things objects) (any, error) {
	source, path := from.Split()
	var value any
	sent := true
	switch source {
	case catalog.FromBody:
		value = r.arguments[bodyInput]
	case catalog.FromPath:
		value = r.arguments
	default:
		value, sent = things[source], false
	}
	for _, name := range path {
		object, _ := value.(map[string]any)
		value = object[name]
	}
	if !sent && (value == nil || value == "") {
		return nil, badAnswer(r.write)
	}
	return value, nil
}

// ask sends a read and returns its answer. For a list, items are its items, and not nil, and counts
// is the object that they came in, or nil when they came as an array.
func (r reader) ask(ctx context.Context, read catalog.Operation, values map[string]any) (
	value any, items []any, counts map[string]any, err error,
) {
	segments, query, err := request(read, values, r.session.Organization().ID.String())
	if err != nil {
		return nil, nil, nil, err
	}
	var answer json.RawMessage
	err = r.session.Read(ctx, &answer, query, segments...)
	if errors.Is(err, permitapi.ErrTooLong) {
		return nil, nil, nil, errLongAnswer
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if r.weighed.Add(weight(answer)) > maxWeight {
		return nil, nil, nil, errLongAnswer
	}
	if value, err = decode(answer); err != nil {
		return nil, nil, nil, fmt.Errorf("the answer to %s: %w", read.ID, err)
	}
	if read.List == catalog.ListNone {
		return value, nil, nil, nil
	}
	items, isList := value.([]any)
	if !isList && read.List != catalog.ListArray {
		counts, _ = value.(map[string]any)
		items, _ = counts["data"].([]any)
	}
	if items == nil {
		err = badAnswer(read)
	}
	return value, items, counts, err
}

// weight returns about how much memory a JSON text takes once it is decoded: its own size, and more
// for each value. A list of zeros takes 16 times its size, and one of small objects 46 times.
func weight(text []byte) int64 {
	total, quoted := len(text), false
	for i := 0; i < len(text); i++ {
		switch b := text[i]; {
		case b == '\\':
			// Only a text has one, and what comes after it does not end the text.
			i++
		case b == '"':
			quoted = !quoted
		case quoted:
		case b == '{':
			total += weightOfObject
		case b == '[', b == ',', b == ':':
			total += weightOfValue
		}
	}
	return int64(total)
}

// badAnswer says that Permit answered something that a plan cannot be made from.
func badAnswer(operation catalog.Operation) error {
	return fmt.Errorf("%w: an answer for the plan of %s is not what the specification says",
		permitapi.ErrUnavailable, operation.ID)
}

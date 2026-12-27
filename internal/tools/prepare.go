package tools

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/change"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/plan"
)

// Why a write is refused before it is sent.
const (
	errExists = inputError("What this creates is there already. Use an operation that updates it.")
	errGone   = inputError("Permit has nothing there that this could change. Check the ids and" +
		" keys in the arguments.")
	errOtherKey = inputError("The key in the body has to be the key of the user that user_id" +
		" names.")
	errAmbiguous = inputError("The keys in the arguments fit several objects at Permit. Use ids" +
		" instead of keys.")
	errEmptyValue = inputError("A text in the arguments that says what this is about cannot be" +
		" empty.")
	errPolicyID = inputError("The arguments name a part of the policy, such as a role, a relation" +
		" or a permission, by its id. Name it by its key, so that the plan can say what changes.")
	errMembership = inputError("This is about the role tenant-association, which every member" +
		" of a tenant has. Permit does not list who has it, so a plan cannot say what" +
		" changes. A new list of the roles of __tenant has to keep it.")
	errNewKey = inputError(`A key that is "." or ".." cannot be looked up, so this cannot be` +
		" planned.")
)

// membershipRole is the key of the role that Permit gives to every member of a tenant. It leaves
// the role out of the lists of roles and of role assignments, where it would look like nobody's.
const membershipRole = "tenant-association"

// outcome says in a word what a write does to an object.
type outcome string

// The outcomes.
const (
	outcomeCreated   outcome = "created"
	outcomeChanged   outcome = "changed"
	outcomeRemoved   outcome = "removed"
	outcomeUnchanged outcome = "unchanged"
	// outcomeNotThere is of one of many items: there is nothing to remove, or no user to give a
	// role to, and Permit goes on with the others.
	outcomeNotThere outcome = "not_there"
)

// prepared is what a write would do. It comes from reads alone.
type prepared struct {
	// part is about the one object of the write, or about all those of a write on many together.
	// For many, changes and unseen have those of every item, and each path begins with the place of
	// its item in the list, as in "3.email". The outcome is the one of all items that anything
	// happens to, or changed when they have several, and unchanged when nothing happens to any.
	// Nobody has looked for what goes along, and before is nil.
	part

	// items are what a write on many objects does to each, in the order of its list. They are nil
	// for a write on one.
	items []item

	// state is the digest of all that was read, and binding what a plan for the write is valid for.
	state   plan.Digest
	binding plan.Binding
}

// part is what a write would do to one object.
type part struct {
	outcome outcome
	// before is the object as Permit has it, and nil when there is none.
	before  map[string]any
	changes []change.Difference
	// unseen are the fields that an update sends and no read shows. What they have now is not
	// known, so they count as changed.
	unseen []string
	along  []alongList
	// states are what was read, in a form for the digest and in a fixed order.
	states []any
}

// alongList is a list of what changes along with an object.
type alongList struct {
	what string
	// items are those of the first page, with the fields that a plan shows.
	items []any
	// total is how many there are in all, when Permit says so, and more says that there are, or may
	// be, others than items.
	total *int
	more  bool
}

// prepare finds out what a write would do, and sends nothing but reads. The operation has a Change,
// and the arguments have passed checkArguments.
func prepare(
	ctx context.Context, c *call, session *permitapi.Session,
	operation catalog.Operation, arguments map[string]any,
) (prepared, error) {
	r := reader{c.registry.deps.Catalog, session, operation, arguments}
	var out prepared
	var err error
	if operation.Change.Items == "" {
		out.part, err = r.part(ctx)
	} else if out.items, err = r.items(ctx); err == nil {
		out.part = together(out.items)
	}
	if err != nil {
		return prepared{}, err
	}
	if out.state, err = plan.DigestOf(out.states); err != nil {
		return prepared{}, err
	}
	out.binding, err = bindingFor(c, session, operation, arguments)
	return out, err
}

// bindingFor returns what a plan of this caller for the write is valid for.
func bindingFor(
	c *call, session *permitapi.Session, operation catalog.Operation, arguments map[string]any,
) (plan.Binding, error) {
	digest, err := plan.DigestOf(arguments)
	return plan.Binding{
		Caller: c.caller.Key(), Organization: session.Organization().ID,
		Operation: operation.ID, Scope: operation.Tier.Scope(), Arguments: digest,
	}, err
}

// part finds out what the write does to the object that the arguments name.
func (r reader) part(ctx context.Context) (part, error) {
	write := r.write.Change
	body, _ := r.arguments[bodyInput].(map[string]any)
	for _, path := range write.Keys {
		if hasID(body, strings.Split(path, ".")) {
			return part{}, errPolicyID
		}
	}
	updates := write.Kind == catalog.KindUpdate || write.Kind == catalog.KindReplace
	creates := write.Kind == catalog.KindCreate || write.Kind == catalog.KindReplace
	before, err := r.object(ctx)
	switch {
	case creates && errors.Is(err, permitapi.ErrSegment):
		return part{}, errNewKey
	case err != nil:
		return part{}, err
	case aboutMembers(write, before, body):
		return part{}, errMembership
	case !creates && before == nil:
		return part{}, errGone
	case write.Kind == catalog.KindCreate && before != nil && !write.Idempotent:
		return part{}, errExists
	}
	if body, err = r.taken(ctx, before, body); err != nil {
		return part{}, err
	}
	paths := r.shown(write.Before)
	shown, data := newFields(paths), dataPaths(paths)
	picked, _ := shown.pick(before)
	known, _ := picked.(map[string]any)
	gone := deletes(write, before, body)
	left := after(write, gone.inside(known), nested(write, body))
	out := part{before: before, changes: change.Diff(known, left, data)}
	// There is nothing to compare with when the write creates the object.
	if before != nil && updates {
		out.unseen = shown.hidden(nil, replaced(write, before, body))
	}
	out.outcome = outcomeOf(write.Kind, before != nil, len(out.changes)+len(out.unseen) > 0)
	// The state is all of the object, with what nobody decided to show, unless parts of it do not
	// matter. The urn is there because it can be one that Permit makes.
	out.states = []any{nil, body["urn"]}
	if before == nil {
		return out, nil
	}
	out.states[0] = change.State(before, data)
	if write.Before.Show != nil {
		out.states[0] = change.State(known, data)
	}
	goes := removals{reader: r, deleted: gone, before: before}
	for _, along := range write.Along {
		var lists []alongList
		if lists, err = goes.along(ctx, along); err != nil {
			return part{}, err
		}
		for _, list := range lists {
			out.along = append(out.along, list)
			out.states = append(out.states, list.total,
				change.State(list.items, dataPaths(r.shown(along.Lookup))))
		}
	}
	return out, nil
}

// aboutMembers reports whether a write is about membershipRole: an assignment of it, the role
// itself, or roles of the type of tenants that leave it out and so delete it.
func aboutMembers(write *catalog.Change, before, body map[string]any) bool {
	roles, isSent := body["roles"].(map[string]any)
	_, stays := roles[membershipRole]
	return body["role"] == membershipRole ||
		write.Before.Read == "get_role" && before["key"] == membershipRole ||
		isSent && !stays && before["key"] == tenantType
}

// taken returns a body as Permit takes it, for the replacements that have a rule of their own.
func (r reader) taken(ctx context.Context, before, body map[string]any) (map[string]any, error) {
	switch r.write.ID {
	case "replace_resource":
		return r.named(ctx, before, body)
	case "replace_user":
		// Permit looks for the user in the path, and creates one with the key in the body.
		key := r.arguments["user_id"]
		if before != nil {
			key = before["key"]
		}
		if body["key"] != key {
			return nil, errOtherKey
		}
	}
	return body, nil
}

// replaced returns the parts of a body that take the place of something that is there: not what is
// added to a list, and not a part with a new key.
func replaced(write *catalog.Change, before, body map[string]any) map[string]any {
	left := maps.Clone(body)
	for _, field := range write.Adds {
		delete(left, field)
	}
	for _, along := range write.Along {
		if sent, isSent := left[along.Of].(map[string]any); isSent {
			known, _ := before[along.Of].(map[string]any)
			sent = maps.Clone(sent)
			maps.DeleteFunc(sent, func(key string, _ any) bool {
				_, there := known[key]
				return !there
			})
			left[along.Of] = sent
		}
	}
	return left
}

// nested returns a body with its texts where the object has them. See Change.Nested.
func nested(write *catalog.Change, body map[string]any) map[string]any {
	var nest func(value any, path []string) any
	nest = func(value any, path []string) any {
		if text, isText := value.(string); isText && len(path) == 1 {
			return map[string]any{path[0]: text}
		}
		object, isObject := value.(map[string]any)
		if !isObject || len(path) == 1 {
			return value
		}
		object = maps.Clone(object)
		for name, field := range object {
			if path[0] == "*" || path[0] == name {
				object[name] = nest(field, path[1:])
			}
		}
		return object
	}
	for _, path := range write.Nested {
		body, _ = nest(body, strings.Split(path, ".")).(map[string]any)
	}
	return body
}

// outcomeOf returns what a write of the kind does to an object. there says that the object exists,
// and changes that something about it does.
func outcomeOf(kind catalog.Kind, there, changes bool) outcome {
	switch {
	case !there:
		return outcomeCreated
	case kind == catalog.KindDelete:
		return outcomeRemoved
	case changes:
		return outcomeChanged
	}
	return outcomeUnchanged
}

// hasID reports whether there is an id at the path below value, in any item of the lists there.
func hasID(value any, path []string) bool {
	switch value := value.(type) {
	case []any:
		return slices.ContainsFunc(value, func(item any) bool { return hasID(item, path) })
	case map[string]any:
		for name, field := range value {
			if len(path) > 0 && (path[0] == "*" || path[0] == name) && hasID(field, path[1:]) {
				return true
			}
		}
	case string:
		// A permission is "document:read", and Permit takes the id of the resource type there too.
		return len(path) == 0 &&
			(isID(value) || slices.ContainsFunc(strings.Split(value, ":"), isID))
	}
	return false
}

// isID reports whether Permit takes a text for an id. It reads every one that Python's UUID does:
// that drops "urn:" and "uuid:", the braces around it and all dashes, and reads the 32 characters
// left as a number.
func isID(text string) bool {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "urn:", ""), "uuid:", "")
	text = strings.ReplaceAll(strings.Trim(text, "{}"), "-", "")
	return utf8.RuneCountInString(text) == 32 && !strings.ContainsFunc(text, func(r rune) bool {
		return !unicode.IsDigit(r) && !unicode.IsSpace(r) && !unicode.IsControl(r) &&
			!strings.ContainsRune("abcdefABCDEFxX_+", r)
	})
}

// after returns the state that a write leaves behind. before is empty when the object is not there.
func after(write *catalog.Change, before, body map[string]any) map[string]any {
	items, _ := body[write.List].([]any)
	switch write.Kind {
	case catalog.KindCreate:
		if len(before) > 0 {
			return before
		}
		return body
	case catalog.KindUpdate, catalog.KindReplace:
		return change.Update(before, body,
			change.Rules{Merge: write.Merge, NullKeeps: write.NullKeeps})
	case catalog.KindAdd:
		return change.Add(before, write.List, items)
	case catalog.KindRemove:
		return change.Remove(before, write.List, items)
	case catalog.KindDelete:
	}
	return nil
}

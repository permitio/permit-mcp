package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

const (
	// maxItems is how many items a write on many objects may have. Permit takes more, but it writes
	// many of them one by one, and has the time of one request for all. Each is also looked up
	// before the write, in stateTime, and after it, in what that leaves of writeTime. This takes up
	// to four reads one after the other, so they all fit when a read takes a third of a second.
	// Only an item that has to be looked for on more pages of a list takes more.
	maxItems = 50
	// maxReads is how many of the reads for them run at once.
	maxReads = 8
)

// noteManyItems is about the input schema of a write on many objects, which is that of Permit.
const noteManyItems = "One call takes at most 50 items, whatever the input schema says."

// Why a write on many objects is refused before it is sent.
const (
	errNoItems   = inputError("The list of items is empty, so there is nothing to do.")
	errManyItems = inputError("One call takes at most 50 items. Make several calls.")
	errSameItem  = inputError("Two items are about the same object, by its key or by its id. Name" +
		" each object once.")
	errNotSame = inputError("What is there has another key or tenant than the item, and this can" +
		" change neither. Name it by its key, and leave its tenant as it is.")
	errInstanceID = inputError("Permit takes no id here. Name the resource instance as type:key.")
	errTenantRole = inputError(
		"Leave resource out for a role that belongs to no resource type, and" +
			" name its permissions as type:action.",
	)
	errNoUser = inputError(
		"The user does not exist, and then Permit assigns none of the roles." +
			" Create the user first, or say with missing_user_policy what happens to such an item.",
	)
	errNoSuchInstance = inputError(
		"Permit finds no such resource instance in the tenant, and then it refuses the whole" +
			" call. Leave this item out.",
	)
)

// The notes of an item of bulk_assign_role.
const (
	noteNewUser = "The user does not exist and is created too."
	noteNoUser  = "The user does not exist, so missing_user_policy leaves this item out."

	noteNoUserOnInstance = noteNoUser +
		" Permit still creates the resource instance when there is none."
)

// The writes on many objects that do something no other one does.
const (
	bulkAssign          = "bulk_assign_role"
	bulkUnassign        = "bulk_unassign_role"
	bulkDeleteInstances = "bulk_delete_resource_instances"
	bulkReplaceRoles    = "bulk_create_or_replace_roles"
)

// item is what a write on many objects does to the one that an item of its list is about.
type item struct {
	part

	// names are the values of the item that say which object that is.
	names map[string]any
	// note says what else there is to know, in a fixed text.
	note string
	// identity is the same for two items that are about the same object.
	identity any
}

// itemsOf returns the list of a write that has Items.
func itemsOf(write catalog.Operation, arguments map[string]any) []any {
	value, _ := reader{arguments: arguments}.at(write.Change.Items, nil)
	items, _ := value.([]any)
	return items
}

// checkItems returns an inputError when the list of a write on many objects cannot be planned,
// whatever Permit has. Any other write passes.
func checkItems(write catalog.Operation, arguments map[string]any) error {
	if write.Change == nil || write.Change.Items == "" {
		return nil
	}
	items := itemsOf(write, arguments)
	switch {
	case len(items) == 0:
		return errNoItems
	case len(items) > maxItems:
		return errManyItems
	}
	seen := make([]any, len(items))
	for i, body := range items {
		seen[i] = reader{write: write, arguments: arguments}.forItem(body).names()
	}
	return checkOnce(seen)
}

// names returns the values by which the reader of an item looks up what the item is about. An item
// that is a text has only itself.
func (r reader) names() map[string]any {
	names := map[string]any{}
	for _, value := range r.write.Change.Before.With {
		from, _ := value.(catalog.From)
		source, path := from.Split()
		if source != catalog.FromBody {
			continue
		}
		name := "ident"
		if len(path) > 0 {
			name = path[len(path)-1]
		}
		// The arguments always lead somewhere, if only to nothing.
		if named, _ := r.at(from, nil); named != nil {
			names[name] = named
		}
	}
	return names
}

// checkOnce returns an error when two of the values are the same.
func checkOnce(values []any) error {
	seen := map[string]bool{}
	for _, value := range values {
		text, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("the names of an item: %w", err)
		}
		if seen[string(text)] {
			return errSameItem
		}
		seen[string(text)] = true
	}
	return nil
}

// items finds out what the write does to each of the objects in its list, in the order of the list.
func (r reader) items(ctx context.Context) ([]item, error) {
	bodies := itemsOf(r.write, r.arguments)
	items := make([]item, len(bodies))
	err := atOnce(ctx, len(bodies), func(ctx context.Context, i int) error {
		of := r.forItem(bodies[i])
		one, err := of.item(ctx)
		one.names = of.names()
		if one.identity == nil {
			one.identity = one.names
		}
		items[i] = one
		return atItem(i, err)
	})
	if err == nil && r.write.ID == bulkAssign {
		err = r.missingUsers(ctx, items)
	}
	if err == nil && slices.ContainsFunc(items, func(one item) bool {
		return one.outcome == outcomeNotThere
	}) {
		// Permit finds nothing either in an environment that is not there.
		_, err = r.one(ctx, readEnvironment)
	}
	if err != nil {
		return nil, err
	}
	identities := make([]any, len(items))
	for i := range items {
		identities[i] = items[i].identity
	}
	return items, checkOnce(identities)
}

// atItem says in an inputError which item it is about.
func atItem(i int, err error) error {
	if input, ok := errors.AsType[inputError](err); ok {
		return inputError(fmt.Sprintf("Item %d of the list, counted from 0: %s", i, input))
	}
	return err
}

// forItem returns the reader for the object that one item of the list is about, which takes the
// place of the body.
func (r reader) forItem(body any) reader {
	write := *r.write.Change
	if sent, isObject := body.(map[string]any); isObject {
		filled := map[string]any{}
		maps.Copy(filled, write.Resets)
		maps.Copy(filled, sent)
		if r.write.ID == bulkReplaceRoles {
			// Without a resource type it is a role of tenants, which shows none.
			if filled["resource"] == nil {
				delete(filled, "resource")
			} else {
				write.Before = catalog.Lookup{Read: "get_resource_role", With: map[string]any{
					"resource_id": catalog.From("body.resource"),
					"role_id":     catalog.From("body.key"),
				}}
			}
		}
		body = filled
	}
	r.write.Change = &write
	r.arguments = maps.Clone(r.arguments)
	r.arguments[bodyInput] = body
	return r
}

// item finds out what the write does to the object of an item, for which r is.
func (r reader) item(ctx context.Context) (item, error) {
	body := r.arguments[bodyInput]
	if ident, _ := body.(string); r.write.ID == bulkDeleteInstances && isID(ident) {
		return item{}, errInstanceID
	}
	if sent, _ := body.(map[string]any); r.write.ID == bulkReplaceRoles &&
		sent["resource"] == tenantType {
		// The read would show the permissions for all types without the types.
		return item{}, errTenantRole
	}
	found, err := r.part(ctx)
	write := r.write.Change
	if errors.Is(err, errGone) && write.Idempotent {
		return item{outcome: outcomeNotThere, states: []any{nil}}, nil
	}
	if err != nil {
		return item{}, err
	}
	sent, _ := body.(map[string]any)
	for _, field := range write.Same {
		if found.before != nil && sent[field] != found.before[field] {
			return item{}, errNotSame
		}
	}
	return item{part: found, identity: found.before["id"]}, nil
}

// missingUsers finds out which users of the roles that are new do not exist, and what
// missing_user_policy says of them. Permit decides so for an assignment that is there too, but only
// a user who exists has one.
func (r reader) missingUsers(ctx context.Context, items []item) error {
	var users []any
	having := map[any][]int{}
	for i := range items {
		if user := items[i].names["user"]; items[i].outcome == outcomeCreated {
			if having[user] == nil {
				users = append(users, user)
			}
			having[user] = append(having[user], i)
		}
	}
	policy := r.arguments["missing_user_policy"]
	write := *r.write.Change
	write.Before = catalog.Lookup{
		Read: "get_user", With: map[string]any{"user_id": catalog.From(catalog.FromBody)},
	}
	r.write.Change = &write
	return atOnce(ctx, len(users), func(ctx context.Context, n int) error {
		user, err := r.forItem(users[n]).object(ctx)
		if err != nil {
			return err
		}
		// No two users have an item in common.
		for _, i := range having[users[n]] {
			one := &items[i]
			one.states = append(one.states, user["id"])
			switch {
			case user != nil:
				same := maps.Clone(one.names)
				same["user"] = user["id"]
				one.identity = same
			case policy == "create":
				one.note = noteNewUser
			case policy == "ignore":
				one.outcome, one.changes, one.note = outcomeNotThere, nil, noteNoUser
				if strings.Contains(text(one.names["resource_instance"]), ":") {
					one.note = noteNoUserOnInstance
				}
			default:
				return atItem(i, errNoUser)
			}
		}
		return nil
	})
}

// together returns what a write does to all the objects of its list.
func together(items []item) part {
	all := part{outcome: outcomeUnchanged}
	for i, one := range items {
		for _, difference := range one.changes {
			difference.Path = fmt.Sprintf("%d.%s", i, difference.Path)
			all.changes = append(all.changes, difference)
		}
		for _, field := range one.unseen {
			all.unseen = append(all.unseen, fmt.Sprintf("%d.%s", i, field))
		}
		all.states = append(all.states, one.states)
		switch {
		case one.outcome == outcomeUnchanged, one.outcome == outcomeNotThere:
		case all.outcome == outcomeUnchanged:
			all.outcome = one.outcome
		case all.outcome != one.outcome:
			all.outcome = outcomeChanged
		}
	}
	return all
}

// atOnce calls f for each number below count, for at most maxReads of them at once, and returns
// when no call runs any more. The first error ends the others and is the one that it returns. A
// panic of f comes out of atOnce as a workerPanic, also after an error, and the guard of the server
// covers it.
func atOnce(ctx context.Context, count int, f func(ctx context.Context, i int) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		running  sync.WaitGroup
		next     atomic.Int64
		once     sync.Once
		first    error
		panicked atomic.Pointer[workerPanic]
	)
	end := func(err error) {
		once.Do(func() {
			first = err
			next.Store(int64(count))
			cancel()
		})
	}
	for range min(count, maxReads) {
		running.Go(func() {
			defer func() {
				if recover() != nil {
					panicked.CompareAndSwap(nil, &workerPanic{debug.Stack()})
					end(nil)
				}
			}()
			for i := next.Add(1) - 1; i < int64(count); i = next.Add(1) - 1 {
				if err := f(ctx, int(i)); err != nil {
					end(err)
				}
			}
		})
	}
	running.Wait()
	if with := panicked.Load(); with != nil {
		panic(with)
	}
	return first
}

// workerPanic is what a panic on a goroutine of atOnce comes out as. That goroutine is gone then,
// and its stack is what leads to the mistake.
type workerPanic struct{ stack []byte }

// Stack returns the stack of the goroutine that panicked.
func (p *workerPanic) Stack() []byte { return p.stack }

package tools

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// maxLookups is how many requests a plan sends for the single parts that a write deletes, and for
// the condition sets that go with them. The lists that it looks through come on top of that: one
// for each kind of part at most, and maxPages bounds each.
const maxLookups = 50

// tenantType is the key of the resource type that stands for tenants.
const tenantType = "__tenant"

const (
	errManyRemoved = inputError("This deletes so much at once that a plan cannot look up all that" +
		" goes along with it. Delete less at a time.")

	// rulesOfSets are what goes along with condition sets that go along themselves, rulesOfSet what
	// goes along with a set that is deleted, and rulesOfRole with an environment role.
	rulesOfSets = "condition set rules with one of these condition sets"
	rulesOfSet  = "condition set rules with this set or one below it"
	rulesOfRole = "condition set rules with the user set of the role or one below it"
	// setsLeft are condition sets that do not go along with an attribute, although they use it.
	setsLeft = "condition sets that stay, with a condition on an attribute that goes"
)

// deleted are the parts of a resource type that a write deletes. An environment role is one of the
// type of tenants.
type deleted struct {
	// typeID and typeKey are those of the type. typeID is that of another object that goes itself,
	// such as a resource instance.
	typeID, typeKey string
	// whole says that the type itself goes, with all its parts.
	whole bool
	// parts has the parts by the field that they are in, such as roles, and by their keys.
	parts map[string]map[string]any
}

// deletes returns the parts that a write deletes of the object before: those that an update leaves
// out, where null leaves out none, or all parts of an object that goes itself. For a delete of one
// part there are none yet, and one adds it.
func deletes(write *catalog.Change, before, body map[string]any) deleted {
	if write.Kind == catalog.KindDelete && write.Before.Read == "get_role" {
		return deleted{typeKey: tenantType, parts: map[string]map[string]any{
			"roles": {text(before["key"]): before},
		}}
	}
	gone := deleted{
		typeID: text(before["id"]), typeKey: text(before["key"]),
		whole: write.Kind == catalog.KindDelete && write.Part == nil,
		parts: map[string]map[string]any{},
	}
	if gone.whole {
		for field, value := range before {
			// What is no map of parts is none that anybody asks for.
			gone.parts[field], _ = value.(map[string]any)
		}
		return gone
	}
	for _, along := range write.Along {
		parts, _ := before[along.Of].(map[string]any)
		if sent, isSent := body[along.Of].(map[string]any); isSent {
			gone.parts[along.Of] = maps.Clone(parts)
			maps.DeleteFunc(gone.parts[along.Of], func(key string, _ any) bool {
				_, stays := sent[key]
				return stays
			})
		}
	}
	return gone
}

// one adds the part of the object before that the arguments of a delete name. It takes no id, not
// even one that is the key of a part: Permit could delete the part that has it as its id.
func (d deleted) one(name *catalog.Part, before, arguments map[string]any) error {
	parts, _ := before[name.Of].(map[string]any)
	key := text(arguments[name.By])
	part, there := parts[key]
	switch {
	case isID(key):
		return errPolicyID
	case !there:
		return errGone
	}
	d.parts[name.Of] = map[string]any{key: part}
	return nil
}

// text returns a value that is a text, and "" for any other.
func text(value any) string {
	found, _ := value.(string)
	return found
}

// has reports whether the part with a key goes. field is what the part is in.
func (d deleted) has(field string, key any) bool {
	_, goes := d.parts[field][text(key)]
	return goes
}

// inside returns the type without the parts that go, and without what goes along inside it: the
// actions in its action groups, and what splitRole takes out of its roles.
func (d deleted) inside(known map[string]any) map[string]any {
	left := maps.Clone(known)
	for field, change := range map[string]func(any) any{
		"action_groups": func(group any) any {
			actions, _ := group.([]any)
			stay, _ := split(actions, func(action any) bool { return d.has("actions", action) })
			return stay
		},
		"roles": func(value any) any {
			role, _ := value.(map[string]any)
			stays, _ := d.splitRole(role, true)
			return stays
		},
	} {
		if parts, there := known[field].(map[string]any); there {
			changed := map[string]any{}
			for key, part := range parts {
				changed[key] = change(part)
			}
			left[field] = changed
		}
	}
	for field := range d.parts {
		if parts, there := left[field].(map[string]any); there {
			parts = maps.Clone(parts)
			maps.DeleteFunc(parts, func(key string, _ any) bool { return d.has(field, key) })
			left[field] = parts
		}
	}
	return left
}

// splitRole returns a role without the texts and rules in it that name a part that goes, and these
// alone, or nil when there are none. own says that it is a role of the type. Only such a role can
// extend roles of the type and have rules that use a relation of it. Its permissions are the keys
// of actions and action groups, and those of every other role have the key of a type before them.
func (d deleted) splitRole(role map[string]any, own bool) (stays, goes map[string]any) {
	stays, goes = maps.Clone(role), map[string]any{}
	take := func(from, stays, goes map[string]any, field string, uses func(any) bool) {
		items, _ := from[field].([]any)
		if stay, gone := split(items, uses); gone != nil {
			stays[field], goes[field] = stay, gone
		}
	}
	take(role, stays, goes, "permissions", func(item any) bool {
		// The type of tenants shows the environment roles as its own, with permissions for all
		// types and only the keys of the actions. What they lose is in the list of these roles.
		action, ofType := text(item), own && d.typeKey != tenantType
		if !own {
			action, ofType = strings.CutPrefix(action, d.typeKey+":")
		}
		return ofType && (d.has("actions", action) || d.has("action_groups", action))
	})
	take(role, stays, goes, "extends", func(item any) bool { return own && d.has("roles", item) })
	granted, _ := role["granted_to"].(map[string]any)
	grantedStays, grantedGoes := maps.Clone(granted), map[string]any{}
	take(granted, grantedStays, grantedGoes, "users_with_role", func(item any) bool {
		rule, _ := item.(map[string]any)
		return rule["on_resource"] == d.typeKey && d.has("roles", rule["role"]) ||
			own && d.has("relations", rule["linked_by_relation"])
	})
	if len(grantedGoes) > 0 {
		stays["granted_to"], goes["granted_to"] = grantedStays, grantedGoes
	}
	if len(goes) == 0 {
		return role, nil
	}
	return stays, goes
}

// split returns the items for which goes is false, and those for which it is true, or nil when
// there are none of these.
func split(items []any, goes func(any) bool) (stay, gone []any) {
	stay = []any{}
	for _, item := range items {
		if goes(item) {
			gone = append(gone, item)
		} else {
			stay = append(stay, item)
		}
	}
	return stay, gone
}

// roles returns those of the environment roles that lose something, with what it is.
func (d deleted) roles(items []any) []any {
	return losers(items, func(role map[string]any) map[string]any {
		_, goes := d.splitRole(role, false)
		return goes
	})
}

// types returns those of the other resource types that lose something, with what it is: rules of
// their roles, and the relations to a type that goes. The type of tenants is one of them when an
// environment role goes, and its roles can also extend that one.
func (d deleted) types(items []any) []any {
	return losers(items, func(other map[string]any) map[string]any {
		fromRoles, relations := map[string]any{}, map[string]any{}
		roles, _ := other["roles"].(map[string]any)
		own := other["key"] == d.typeKey
		for key, role := range roles {
			role, _ := role.(map[string]any)
			_, goes := d.splitRole(role, own)
			if goes != nil && (!own || !d.has("roles", key)) {
				fromRoles[key] = goes
			}
		}
		if d.whole {
			relations, _ = other["relations"].(map[string]any)
			relations = maps.Clone(relations)
			maps.DeleteFunc(relations, func(_ string, value any) bool {
				relation, _ := value.(map[string]any)
				return relation["resource"] != d.typeKey
			})
		}
		// What its own roles lose is among the changes.
		if len(fromRoles)+len(relations) == 0 || other["id"] == d.typeID {
			return nil
		}
		lost := map[string]any{}
		for field, parts := range map[string]map[string]any{
			"roles": fromRoles, "relations": relations,
		} {
			if len(parts) > 0 {
				lost[field] = parts
			}
		}
		return lost
	})
}

// losers returns the items that lose something, each as its names with what it loses.
func losers(items []any, loses func(map[string]any) map[string]any) []any {
	found := []any{}
	for _, item := range items {
		object, _ := item.(map[string]any)
		lost := loses(object)
		if lost == nil {
			continue
		}
		for _, name := range []string{"id", "key", "name"} {
			if object[name] != nil {
				lost[name] = object[name]
			}
		}
		found = append(found, lost)
	}
	return found
}

// sets returns those of the condition sets that use an attribute that goes, or that are on a type
// that does, and all sets below them.
func (d deleted) sets(items []any) []any {
	gone := map[string]bool{}
	for count := -1; count < len(gone); {
		count = len(gone)
		for _, item := range items {
			set, _ := item.(map[string]any)
			parent := text(set["parent_id"])
			if gone[parent] || set["resource_id"] == d.typeID &&
				(d.whole || d.inCondition(set["conditions"])) {
				gone[text(set["id"])] = true
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(items), func(item any) bool {
		set, _ := item.(map[string]any)
		return !gone[text(set["id"])]
	})
}

// invites returns those of the invites that are to a resource instance that goes.
func (d deleted) invites(items []any) []any {
	return slices.DeleteFunc(slices.Clone(items), func(item any) bool {
		invite, _ := item.(map[string]any)
		return invite["resource_instance_id"] != d.typeID
	})
}

// left returns those of the condition sets that stay, although they use an attribute that goes:
// user sets, sets on another type, and sets where Permit does not see it. gone are those that go.
func (d deleted) left(items, gone []any) []any {
	goes := map[string]bool{}
	for _, item := range gone {
		set, _ := item.(map[string]any)
		goes[text(set["id"])] = true
	}
	return slices.DeleteFunc(slices.Clone(items), func(item any) bool {
		set, _ := item.(map[string]any)
		return goes[text(set["id"])] || !d.within(set["conditions"], set["resource_id"] == d.typeID)
	})
}

// within reports whether a value of a condition names an attribute that goes, however deep in it.
// own says that the condition is that of a set on the type.
func (d deleted) within(value any, own bool) bool {
	switch value := value.(type) {
	case []any:
		return slices.ContainsFunc(value, func(item any) bool { return d.within(item, own) })
	case map[string]any:
		for name, inner := range value {
			if d.isReference(name, own) || name == "ref" && d.isReference(text(inner), own) ||
				d.within(inner, own) {
				return true
			}
		}
	}
	return false
}

// inCondition reports whether the condition of a set on the type uses an attribute that goes. It
// looks where Permit does, which does not see what is inside a "not" and keeps such a set.
func (d deleted) inCondition(condition any) bool {
	object, _ := condition.(map[string]any)
	for name, value := range object {
		// Only "allOf" and "anyOf" have a list, of other conditions.
		if conditions, isList := value.([]any); d.isReference(name, true) ||
			isList && slices.ContainsFunc(conditions, d.inCondition) {
			return true
		}
		comparison, _ := value.(map[string]any)
		for _, operand := range comparison {
			operands, isList := operand.([]any)
			if !isList {
				operands = []any{operand}
			}
			if slices.ContainsFunc(operands, func(operand any) bool {
				reference, _ := operand.(map[string]any)
				return d.isReference(text(reference["ref"]), true)
			}) {
				return true
			}
		}
	}
	return false
}

// isReference reports whether a text such as "resource.owner" names an attribute that goes, where
// "resource" is the type only in the condition of a set on it, which own says that this is. The
// types that Permit makes itself, such as __user, have a name of their own in all conditions.
func (d deleted) isReference(name string, own bool) bool {
	object, path, _ := strings.Cut(name, ".")
	if end := strings.IndexAny(path, ".[]"); end >= 0 {
		path = path[:end]
	}
	return d.has("attributes", path) && (own && object == "resource" ||
		"__"+object == d.typeKey || object == "subject" && d.typeKey == "__user")
}

// removals finds out what goes along with the parts that a write deletes, outside of the object
// that they are in.
type removals struct {
	reader
	deleted

	before map[string]any
	// lookups is how many requests were sent for single parts.
	lookups int
}

// along returns the lists that are called for by one of Change.Along. There are none when it is
// about parts and none of them goes.
func (r *removals) along(ctx context.Context, along catalog.Along) ([]alongList, error) {
	parts := r.parts[along.Of]
	if along.Of != "" && len(parts) == 0 {
		return nil, nil
	}
	if along.Scan {
		return r.scanFor(ctx, along)
	}
	if along.Of == "" {
		deletes := r.write.Change.Kind == catalog.KindDelete
		if deletes && along.Read == "get_condition_set_descendants" {
			return r.setsBelow(ctx, along)
		}
		list, err := r.reader.along(ctx, along, objects{catalog.FromBefore: r.before})
		return []alongList{list}, err
	}
	keys := slices.Sorted(maps.Keys(parts))
	all, err := r.lookUp(ctx, along.What, len(keys), func(i int) (catalog.Along, objects) {
		part, _ := parts[keys[i]].(map[string]any)
		part = maps.Clone(part)
		if part == nil {
			part = map[string]any{}
		}
		part["key"] = keys[i]
		return along, objects{catalog.FromBefore: r.before, catalog.FromPart: part}
	})
	return []alongList{all}, err
}

// setsBelow returns the condition sets below one that goes, and the rules of all these sets. That
// one is the object, or the user set that Permit makes for an environment role. Not every role has
// one, and then nothing goes along.
func (r *removals) setsBelow(ctx context.Context, along catalog.Along) ([]alongList, error) {
	set, what := r.before, rulesOfSet
	if r.write.ID == "delete_role" {
		what = rulesOfRole
		key, err := r.at(catalog.FromBefore+".key", objects{catalog.FromBefore: r.before})
		if err != nil {
			return nil, err
		}
		set, err = r.called(ctx, "get_condition_set",
			map[string]any{"condition_set_id": generatedSet + text(key)})
		if err != nil || set == nil {
			return []alongList{noneOf(along.What), noneOf(what)}, err
		}
	}
	below, err := r.reader.along(ctx, along, objects{catalog.FromBefore: set})
	if err != nil {
		return nil, err
	}
	// A list that does not have all sets below it is too long for maxLookups.
	rules, err := r.rulesOf(ctx, what, append([]any{set}, below.items...))
	return []alongList{below, rules}, err
}

// lookUp sends as many requests as count, each about what of returns for its number, and returns
// all that goes along as one list of what, in the order of the numbers.
func (r *removals) lookUp(
	ctx context.Context, what string, count int, of func(i int) (catalog.Along, objects),
) (alongList, error) {
	if r.lookups += count; r.lookups > maxLookups {
		return alongList{}, errManyRemoved
	}
	lists := make([]alongList, count)
	err := atOnce(ctx, count, func(ctx context.Context, i int) (err error) {
		along, things := of(i)
		lists[i], err = r.reader.along(ctx, along, things)
		return err
	})
	if err != nil {
		return alongList{}, err
	}
	all := noneOf(what)
	for _, list := range lists {
		all.items, all.more = append(all.items, list.items...), all.more || list.more
		if all.total != nil && list.total != nil {
			*all.total += *list.total
		} else {
			all.total = nil
		}
	}
	return all, nil
}

// noneOf returns a list of what, with nothing in it.
func noneOf(what string) alongList {
	return alongList{what: what, items: []any{}, total: new(int)}
}

// scanFor looks through a list for the items that use a part that goes. When these are condition
// sets, their rules go as well, and there can be others that use the part and stay. With the whole
// type the rules have a list already, by the actions that they allow, and all its sets go.
func (r *removals) scanFor(ctx context.Context, along catalog.Along) ([]alongList, error) {
	read, values, err := r.values(along.Lookup, objects{catalog.FromBefore: r.before})
	if err != nil {
		return nil, err
	}
	uses := map[string]func(deleted, []any) []any{
		"list_roles": deleted.roles, "list_resources": deleted.types,
		"list_condition_sets": deleted.sets, "list_user_invites": deleted.invites,
	}[read.ID]
	if uses == nil {
		return nil, fmt.Errorf("tools: no plan can look through %s", read.ID)
	}
	all, complete, err := r.scan(ctx, read, values)
	if err != nil {
		return nil, err
	}
	only := r.deleted
	if along.Of != "" {
		// The parts of one kind only, because each kind has a list of its own.
		only.parts = map[string]map[string]any{along.Of: r.parts[along.Of]}
	}
	listOf := func(what string, items []any) alongList {
		picked, _ := newFields(r.shown(along.Lookup)).pick(items)
		list := alongList{what: what, more: !complete}
		list.items, _ = picked.([]any)
		if complete {
			list.total = new(len(items))
		}
		return list
	}
	gone := uses(only, all)
	lists := []alongList{listOf(along.What, gone)}
	if read.ID != "list_condition_sets" || r.whole {
		return lists, nil
	}
	rules, err := r.rulesOf(ctx, rulesOfSets, gone)
	if !complete {
		rules.more, rules.total = true, nil
	}
	left := listOf(setsLeft, only.left(all, gone))
	left.explains = true
	return append(lists, rules, left), err
}

// rulesOf returns the rules of condition sets, as a list of what.
func (r *removals) rulesOf(ctx context.Context, what string, sets []any) (alongList, error) {
	return r.lookUp(ctx, what, len(sets), func(i int) (catalog.Along, objects) {
		set, _ := sets[i].(map[string]any)
		filter := "resource_set"
		if set["type"] == "userset" {
			filter = "user_set"
		}
		return catalog.Along{
			Read: "list_set_permissions", With: map[string]any{filter: catalog.From("part.id")},
		}, objects{catalog.FromPart: set}
	})
}

package tools

import (
	"context"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/change"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// Why a write about objects in a list is refused before it is sent.
const (
	errObjectID = inputError("Each object in the body needs its id, which is a UUID, and not" +
		" its key.")
	errNoAccess = inputError("The body has to say in permissions what the person gets access to.")
	errNoPlace  = inputError("Permit has no such project or environment in this organization." +
		" Send the ids that list_projects and list_environments show, and with an" +
		" environment_id the project_id of its project.")
	errOtherOrganization = inputError("The organization_id in the body has to be that of the" +
		" organization that this is planned in.")
	errNewAddress = inputError(
		"Write the address of a new member as in name@example.com: without a" +
			" name, spaces or letters outside ASCII. Permit reads an address in other forms too," +
			" so that it could be one of a member.",
	)
	errMe = inputError("Name the member by id. Permit takes \"me\" for the caller only when it" +
		" reads.")
	errOneName = inputError("The body has to name what this is about in one way. Send the id of" +
		" what is there, or the name of what is new, and leave the other field out.")
	errNotNew = inputError("What the body names is there already. Look it up with read and send" +
		" its id, as Permit can find another one by the name.")
	errManyMatch = inputError("Several objects at Permit fit what was sent, so nobody can say" +
		" which one this is about. Name more of what tells them apart.")
	errLongList = inputError("The list at Permit is too long to find in it what this is about, so" +
		" this cannot be planned.")
	errBothSets = inputError("A rule that allows an action cannot have both user_set and" +
		" resource_set here, see PER-23008.")
	errOneOfTwo = inputError("A rule needs a role_key or a user_set, and not both. A resource_set" +
		" cannot take the place of either.")
	errNoKey = inputError("The names in a rule have to be keys: letters from A to Z, digits," +
		" dashes and underscores. That is so for the resource, the action, the role, and the key" +
		" and attribute of a set. Write an attribute without \"user.\" or \"resource.\".")
	errNoText = inputError("The value of a set in a rule is a text, so the operator has to be one" +
		" that works with a text: equals, not-equals, contains or array_contains. When the value" +
		" is a date in the digits 0 to 9, such as 2026-01-31, it can also be less-than," +
		" less-than-equals, greater-than or greater-than-equals.")
	errOddID = inputError("Write an id with 32 characters from 0 to 9 and a to f, with or without" +
		" dashes.")
)

// What a plan says of the projects and environments of which it has only the ids.
const (
	whatPlaces  = "the projects and environments that the body names by id"
	whatGuarded = "the projects that the policy guard covers"
	whatRules   = "the other rules of the policy guard, which Permit applies again"
)

// maxNamed is how many projects of a policy guard a plan reads for their names, which is about as
// many as a question has room for. A guard can be for more than a plan has the time to read.
const maxNamed = 100

// placeID is the id of a project, or that of an environment and of its project.
type placeID struct{ project, environment string }

// places returns what a plan shows of the projects and environments that the body has only the ids
// of. It refuses what Permit does not have, and what an older Permit takes: an environment beside
// another project, and access in an organization that the plan is not about.
func (r reader) places(ctx context.Context, sent []any) ([]alongList, error) {
	if len(sent) > maxItems {
		return nil, errManyItems
	}
	objects := r.write.Change.Objects
	var wanted []placeID
	for _, item := range sent {
		object, _ := item.(map[string]any)
		in, isGiven := object["organization_id"]
		field := objects.IDs[text(object[objects.Type])]
		switch {
		case isGiven && idOf(in) != r.session.Organization().ID.String():
			return nil, errOtherOrganization
		case field == "organization_id":
			continue // A plan says which organization it is about.
		}
		project := placeID{project: idOf(object["project_id"])}
		if !slices.Contains(wanted, project) {
			wanted = append(wanted, project)
		}
		if field == "environment_id" {
			wanted = append(wanted, placeID{project.project, idOf(object[field])})
		}
	}
	if wanted == nil {
		return nil, nil
	}
	return r.shownPlaces(ctx, whatPlaces, wanted)
}

// guarded returns what a plan shows of the projects that a policy guard is for. Its scope has only
// their ids, and Permit applies a new rule in all of them. Beyond maxNamed, the ids are all that a
// plan has of them.
func (r reader) guarded(ctx context.Context) ([]alongList, error) {
	scope, err := r.called(ctx, "get_policy_guard_scope", nil)
	if err != nil {
		return nil, err
	}
	var wanted []placeID
	for _, item := range asList(scope["policy_guard_scope_details"]) {
		detail, _ := item.(map[string]any)
		wanted = append(wanted, placeID{project: idOf(detail["project_id"])})
	}
	// Whatever order Permit lists them in, the same ones get a name: the list is part of the state.
	slices.SortFunc(wanted, func(a, b placeID) int { return strings.Compare(a.project, b.project) })
	named := min(len(wanted), maxNamed)
	lists, err := r.shownPlaces(ctx, whatGuarded, wanted[:named])
	if err != nil {
		return nil, err
	}
	for _, other := range wanted[named:] {
		lists[0].items = append(lists[0].items, map[string]any{"id": other.project})
	}
	return lists, nil
}

// withRules adds the rules of a policy guard to what a plan shows of a new one. Permit applies all
// of them again, so that this can also give and take what the others say.
func (r reader) withRules(ctx context.Context, shown []alongList) ([]alongList, error) {
	rules, err := r.along(ctx, catalog.Along{
		What: whatRules, Explains: true, Read: "list_policy_guard_rules",
	}, nil)
	status, answered := errors.AsType[*permitapi.StatusError](err)
	if answered && status.Code == http.StatusNotFound {
		return shown, nil // The scope is not there, which the read of the rule refuses.
	}
	return append(shown, rules), err
}

// shownPlaces returns what a plan shows of these places, and refuses one that Permit does not have.
// The project of each environment is among them.
func (r reader) shownPlaces(
	ctx context.Context, what string, wanted []placeID,
) ([]alongList, error) {
	found := make([]map[string]any, len(wanted))
	err := atOnce(ctx, len(wanted), func(ctx context.Context, i int) error {
		if wanted[i].project == "" {
			return errNoPlace
		}
		read, id := "get_project", wanted[i].project
		names := map[string]any{"proj_id": id}
		if wanted[i].environment != "" {
			read, id = "get_environment", wanted[i].environment
			names["env_id"] = id
		}
		object, err := r.called(ctx, read, names)
		if err == nil && idOf(object["id"]) != id {
			// There is none, or Permit found one by its key, which can look like an id.
			err = errNoPlace
		}
		// The id has dashes, as it has in the changes of what a member can access.
		found[i] = map[string]any{"id": id, "key": object["key"], "name": object["name"]}
		return err
	})
	if err != nil {
		return nil, err
	}
	list := alongList{what: what, explains: true, items: []any{}, whole: true}
	for i, one := range wanted {
		if one.environment != "" {
			project := found[slices.Index(wanted, placeID{project: one.project})]
			found[i]["project"] = project["key"]
		}
		list.items = append(list.items, found[i])
	}
	return []alongList{list}, nil
}

// idOf returns an id with dashes, whatever form it has, and "" for a value that is none.
func idOf(value any) string {
	id, err := uuid.Parse(text(value))
	if err != nil {
		return ""
	}
	return id.String()
}

// byID returns the objects of a list as a plan compares them. These are texts such as
// "project:<id>", or the value of each by its text when the objects have one. list is one object
// when a body has only one, and nil when there is no list.
func byID(objects *catalog.Objects, list any) (any, error) {
	if list == nil {
		return nil, nil
	}
	names, values := []any{}, map[string]any{}
	for _, item := range asList(list) {
		object, _ := item.(map[string]any)
		kind := text(object[objects.Type])
		// Permit answers with ids without dashes, and takes several forms, so they are compared in
		// one. Else a plan would call new what is there.
		id := idOf(object[objects.IDs[kind]])
		if id == "" {
			return nil, errObjectID
		}
		name := strings.TrimPrefix(kind+":"+id, ":")
		if _, twice := values[name]; twice {
			return nil, errSameItem
		}
		names, values[name] = append(names, name), object[objects.Value]
	}
	if objects.Value == "" {
		return names, nil
	}
	return values, nil
}

// inBody returns a body with its objects where the object has them, as byID has them, and what a
// plan shows of the projects and environments among them.
func (r reader) inBody(
	ctx context.Context, body map[string]any,
) (map[string]any, []alongList, error) {
	write := r.write.Change
	if write.Objects == nil {
		return body, nil, nil
	}
	// The arguments always lead somewhere, if only to nothing.
	list, _ := r.at(write.Objects.In, nil)
	compared, err := byID(write.Objects, list)
	if err != nil {
		return nil, nil, err
	}
	body = maps.Clone(body)
	body[write.List] = compared
	places, err := r.places(ctx, asList(list))
	return body, places, err
}

// inState returns what a plan shows of an object, with its objects as byID has them.
func (r reader) inState(shown map[string]any) (map[string]any, error) {
	write := r.write.Change
	if write.Objects == nil || shown[write.List] == nil {
		return shown, nil
	}
	compared, err := byID(write.Objects, shown[write.List])
	if err != nil {
		// Permit named them, so it is not the caller who has to do something about it.
		return nil, badAnswer(r.write)
	}
	shown = maps.Clone(shown)
	shown[write.List] = compared
	return shown, nil
}

// afterValues is after for a write that sets or removes the values of objects in a list.
func afterValues(write *catalog.Change, before, values map[string]any) map[string]any {
	if write.Kind == catalog.KindAdd {
		return change.Update(before, map[string]any{write.List: values},
			change.Rules{Merge: []string{write.List}})
	}
	there, _ := before[write.List].(map[string]any)
	left := maps.Clone(there)
	maps.DeleteFunc(left, func(name string, _ any) bool {
		_, goes := values[name]
		return goes
	})
	before = maps.Clone(before)
	before[write.List] = left
	return before
}

// namesNew reports whether the body has Change.New in place of the name in Before.
func (r reader) namesNew() (bool, error) {
	write := r.write.Change
	if write.New == "" {
		return false, nil
	}
	var name catalog.From
	for _, value := range write.Before.With {
		// The gate of the catalog has checked that there is one, in the body.
		name, _ = value.(catalog.From)
	}
	sent := func(name catalog.From) bool {
		_, path := name.Split()
		return given(r.arguments[bodyInput], path)
	}
	isNew := sent(write.New)
	if isNew == sent(name) {
		return false, errOneName
	}
	if isNew {
		name = write.New
	}
	value, _ := r.at(name, nil)
	switch {
	case value == nil:
		return false, errOneName
	case isNew && !isPlain(text(value)):
		return false, errNewAddress
	}
	return isNew, nil
}

// isPlain reports whether Permit takes an address as it is. It drops spaces around one, takes the
// one out of "Name <address>", and has rules of its own for letters outside ASCII. The read before
// the write does none of that, and would not find the member whom the write then changes.
func isPlain(address string) bool {
	return address != "" && !strings.ContainsFunc(address, func(letter rune) bool {
		return letter <= ' ' || letter > '~' || letter == '<' || letter == '>'
	})
}

// namedBy returns what the arguments name in the path, and the name of what is new, by where it is
// in the arguments.
func namedBy(operation catalog.Operation, arguments map[string]any) map[string]any {
	named := map[string]any{}
	for _, parameter := range operation.Parameters {
		if value, isGiven := arguments[parameter.Name]; isGiven && parameter.In == "path" {
			named[parameter.Name] = value
		}
	}
	if name, value := newName(operation.Change, arguments); value != nil {
		named[name] = value
	}
	return named
}

// newName returns the text of Change.New, such as the address of a new member, and where it is in
// the arguments. The changes of a plan do not have it. It is nil when there is none.
func newName(write *catalog.Change, arguments map[string]any) (name string, value any) {
	if write.New == "" {
		return "", nil
	}
	value, _ = (reader{arguments: arguments}).at(write.New, nil)
	return string(write.New), value
}

// lookup returns the read of the object that the write is about.
func (r reader) lookup() (catalog.Lookup, error) {
	lookup := r.write.Change.Before
	isNew, err := r.namesNew()
	if isNew {
		lookup.With = maps.Clone(lookup.With)
		for name := range lookup.With {
			lookup.With[name] = r.write.Change.New
		}
	}
	return lookup, err
}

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

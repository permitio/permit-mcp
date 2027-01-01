package tools

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/audit"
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
	errSetID = inputError("Send parent_id and resource_id of a condition set as ids and not as" +
		" keys, because Permit shows only the ids. A user set takes no resource_id.")
	errGroupMember = inputError("Permit does not show whether a group has a role with the key" +
		" member, so this cannot be planned. To put a group into another one, use" +
		" assign_group_to_group and remove_group_from_group.")
	errPolicyID = inputError("The arguments name a part of the policy, such as a resource type," +
		" a role or a permission, by its id. Name it by its key, so that the plan can say what" +
		" changes.")
	errMembership = inputError("This is about the role tenant-association, which every member" +
		" of a tenant has. Permit does not list who has it, so a plan cannot say what" +
		" changes. A new list of the roles of __tenant has to keep it.")
	errTenantType = inputError("The roles of the type __tenant are the environment roles. Use" +
		" create_role, update_role, delete_role, assign_permissions_to_role or" +
		" remove_permissions_from_role, which show and take their permissions as type:action." +
		" update_role also changes their derived role rules, in granted_to.")
	errOnTenant = inputError("A role in a whole tenant takes the tenant alone, so name it in" +
		" tenant and leave resource_instance out.")
	errNewKey = inputError(`A key or a value for the path is empty, "." or "..", or has a slash.` +
		" It cannot be looked up, so this cannot be planned.")
)

// textSlow is for reads that need more than stateTime together, although Permit answers them, and
// errSlowState is why their context has ended then.
const textSlow = "It took too long to read what this change affects. Try again in a minute, or" +
	" change less with one call."

var errSlowState = errors.New("reading the state took too long")

// membershipRole is the key of the role that Permit gives to every member of a tenant. It leaves
// the role out of the lists of roles and of role assignments, where it would look like nobody's.
const membershipRole = "tenant-association"

// groupMemberRole is the key of the role of the members of a group. Permit leaves it out of the
// roles that a group has on other instances.
const groupMemberRole = "member"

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
	// body is the body of the write with the names that Permit shows. See resolved.
	body any
}

// settingsPaths are the settings of a project or an environment in a body. No read shows them, and
// they are a free map: a null, the order of a list and a dot in a name count, as in data.
var settingsPaths = []string{"settings", "target_env.new.settings"}

// alongList is a list of what changes along with an object, or of what explains the change.
type alongList struct {
	what string
	// explains is that of catalog.Along.
	explains bool
	// items are those of the first page, with the fields that a plan shows.
	items []any
	// total is how many there are in all, when Permit says so, and more says that there are, or may
	// be, others than items.
	total *int
	more  bool
	// whole says that a person has to see all items, and not only the first ones.
	whole bool
}

// prepare finds out what a write would do, and sends nothing but reads, for stateTime at most. The
// operation has a Change, and the arguments have passed checkArguments.
func prepare(
	ctx context.Context, c *call, session *permitapi.Session,
	operation catalog.Operation, arguments map[string]any,
) (prepared, error) {
	ctx, stop := context.WithTimeoutCause(ctx, stateTime, errSlowState)
	defer stop()
	r := newReader(c, session, operation, arguments)
	var out prepared
	var err error
	if operation.Change.Items == "" {
		out.part, err = r.part(ctx)
	} else if out.items, err = r.items(ctx); err == nil {
		out.part = together(out.items)
	}
	if errors.Is(err, permitapi.ErrUnavailable) && errors.Is(context.Cause(ctx), errSlowState) {
		err = &applyError{audit.Unavailable, textSlow, err}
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
	if namesPartByID(r.write, r.arguments) {
		return part{}, errPolicyID
	}
	if err := givenOn(write, body); err != nil {
		return part{}, err
	}
	r, named, err := r.resolved(ctx)
	if err != nil {
		return part{}, err
	}
	write = r.write.Change
	body, _ = r.arguments[bodyInput].(map[string]any)
	updates := write.Kind == catalog.KindUpdate || write.Kind == catalog.KindReplace
	creates := write.Kind == catalog.KindCreate || write.Kind == catalog.KindReplace
	isNew, err := r.namesNew()
	if err != nil {
		return part{}, err
	}
	before, err := r.object(ctx)
	switch {
	case creates && errors.Is(err, permitapi.ErrSegment):
		return part{}, errNewKey
	case err != nil:
		return part{}, err
	case aboutMembers(write, before, body):
		return part{}, errMembership
	case aboutTenants(write, before, r.arguments):
		return part{}, errTenantType
	case write.Before.Read == "list_group_roles" && body["role"] == groupMemberRole:
		return part{}, errGroupMember
	case isNew && before != nil:
		return part{}, errNotNew
	case !creates && before == nil && !isNew:
		return part{}, errGone
	case write.Kind == catalog.KindCreate && before != nil && !write.Idempotent:
		return part{}, errExists
	}
	if body, err = r.taken(ctx, before, body); err != nil {
		return part{}, err
	}
	body, places, err := r.inBody(ctx, body)
	if err != nil {
		return part{}, err
	}
	named = append(named, places...)
	paths := r.shown(write.Before)
	shown, data := newFields(paths), dataPaths(paths)
	picked, _ := shown.pick(before)
	known, _ := picked.(map[string]any)
	if known, err = r.inState(known); err != nil {
		return part{}, err
	}
	if write, body, err = placed(write, known, body); err != nil {
		return part{}, err
	}
	if updates {
		body = keepRules(known, body)
	}
	gone := deletes(write, before, body)
	if write.Part != nil {
		if err = gone.one(write.Part, before, r.arguments); err != nil {
			return part{}, err
		}
	}
	left := after(write, gone.inside(known), nested(write, body))
	out := part{
		before: before, body: r.arguments[bodyInput],
		changes: change.Diff(known, left, slices.Concat(data, settingsPaths)),
	}
	// There is nothing to compare with when the write creates the object.
	if before != nil && updates {
		out.unseen = shown.hidden(nil, replaced(write, before, body))
	}
	out.outcome = outcomeOf(write.Kind, before != nil, len(out.changes)+len(out.unseen) > 0)
	// The state is all of the object, with what nobody decided to show, unless parts of it do not
	// matter. The body is there because it can have names that come from reads: a urn that Permit
	// makes, the sets of a rule, and the id of a new member of a group.
	out.states = []any{nil, body}
	out.along = named
	for _, list := range named {
		out.states = append(out.states, list.total, change.State(list.items, nil))
	}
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

// namesPartByID reports whether a write about a part of a resource type names the type or the part
// by an id. Nothing that a plan shows of a part says which type it is of.
func namesPartByID(write catalog.Operation, arguments map[string]any) bool {
	_, inType := arguments["resource_id"]
	if !inType || write.Change.Before.Read == "get_resource" && write.Change.Part == nil {
		return false
	}
	return slices.ContainsFunc(write.Parameters, func(p catalog.Parameter) bool {
		return p.In == "path" && p.Name != "proj_id" && p.Name != "env_id" &&
			isID(text(arguments[p.Name]))
	})
}

// aboutMembers reports whether a write is about membershipRole: an assignment of it, the role
// itself, or roles of the type of tenants that leave it out and so delete it.
func aboutMembers(write *catalog.Change, before, body map[string]any) bool {
	roles, isSent := body["roles"].(map[string]any)
	_, stays := roles[membershipRole]
	// A rule can start from the role, and the role that has the rule shows it.
	return write.At == "" && body["role"] == membershipRole ||
		write.Before.Read == "get_role" && before["key"] == membershipRole ||
		isSent && !stays && before["key"] == tenantType
}

// aboutTenants reports whether a write takes an environment role for one of a resource type. Permit
// lets it, as the type of tenants has these roles. But it shows only the keys of the actions in
// their permissions there, and it deletes more or less along with one than with a role of another
// type.
func aboutTenants(write *catalog.Change, before, arguments map[string]any) bool {
	if write.Part != nil {
		return write.Part.Of == "roles" && before["key"] == tenantType
	}
	return write.Before.Read == "get_resource_role" &&
		(before["resource"] == tenantType || arguments["resource_id"] == tenantType)
}

// givenOn returns why a write cannot give a user a role on the resource instance that it names as
// type:key. A role in a whole tenant takes the tenant alone, so that a question has one way to say
// where a role counts.
func givenOn(write *catalog.Change, body map[string]any) error {
	roles, _ := body["role_assignments"].([]any)
	if write.Before.Read == "list_role_assignments_detailed" && write.Kind != catalog.KindDelete {
		roles = []any{body}
	}
	for _, role := range roles {
		given, _ := role.(map[string]any)
		switch kind, _, isNamed := strings.Cut(text(given["resource_instance"]), ":"); {
		case isNamed && kind == tenantType:
			return errOnTenant
		case isNamed && isID(kind):
			return errPolicyID
		}
	}
	return nil
}

// resolved returns the reader with the names in the body as Permit shows them, for the writes that
// take others too. Without that, a plan would not find what is there, or call a change what is
// none. For the writes that name something by its id alone, it also returns what that is.
func (r reader) resolved(ctx context.Context) (reader, []alongList, error) {
	body, _ := r.arguments[bodyInput].(map[string]any)
	switch r.write.ID {
	case "create_user_invite", "update_user_invite":
		body = asShown(body)
		gives, err := r.access(ctx, body)
		if err != nil {
			return r, nil, err
		}
		return r.forItem(body), gives.named(), nil
	case "approve_user_invite":
		return r.approval(ctx, body)
	case "create_policy_guard_rule", "delete_policy_guard_rule", "delete_policy_guard_scope":
		if r.write.ID == "create_policy_guard_rule" {
			if err := refusedRule(body); err != nil {
				return r, nil, err
			}
		}
		covers, err := r.guarded(ctx)
		if err == nil && r.write.ID == "create_policy_guard_rule" {
			covers, err = r.withRules(ctx, covers)
		}
		return r, covers, err
	case "assign_set_permissions", "unassign_set_permissions":
		sets, err := r.sets(ctx, body)
		if err != nil {
			return r, nil, err
		}
		return r.forItem(sets), nil, nil
	case "create_condition_set":
		return r.forItem(withDefault(body, "type", "userset")), nil, nil
	case "create_group":
		return r.forItem(withDefault(body, "group_resource_type_key", "group")), nil, nil
	}
	if text(body["email"]) != "" {
		return r.forItem(asShown(body)), nil, nil
	}
	return r, nil, nil
}

// keyShape is what a key at Permit looks like.
var keyShape = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// startsWithDate finds the texts that are a date for a rule here. Permit takes one in other digits
// too, but it orders dates as texts, so that none in the digits 0 to 9 would ever be after it.
var startsWithDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)

// comparesTexts reports whether Permit can make a policy from the condition of a set in a rule of a
// policy guard, whose value is always a text.
func comparesTexts(set map[string]any) bool {
	switch text(set["operator"]) {
	case "equals", "not-equals", "contains", "array_contains":
		return true
	case "less-than", "less-than-equals", "greater-than", "greater-than-equals":
		return startsWithDate.MatchString(text(set["value"]))
	}
	return false
}

// refusedRule returns why this server does not plan a new rule of a policy guard, or nil.
func refusedRule(rule map[string]any) error {
	names := []any{rule["resource_key"], rule["action_key"], rule["role_key"]}
	compares := true
	for _, field := range []string{"user_set", "resource_set"} {
		if set, isSet := rule[field].(map[string]any); isSet {
			names = append(names, set["key"], set["attribute"])
			compares = compares && comparesTexts(set)
		}
	}
	for _, name := range names {
		if name != nil && !keyShape.MatchString(text(name)) {
			return errNoKey
		}
	}
	users := rule["user_set"] != nil
	if users == (rule["role_key"] != nil) {
		return errOneOfTwo
	}
	if users && rule["resource_set"] != nil && rule["is_allowed"] != false {
		return errBothSets
	}
	if !compares {
		return errNoText
	}
	return nil
}

// withDefault returns the body with what Permit takes for a field that is left out and that says
// what is made.
func withDefault(body map[string]any, field, value string) map[string]any {
	if _, isSent := body[field]; isSent {
		return body
	}
	body = maps.Clone(body)
	body[field] = value
	return body
}

// asShown returns the body of an invite or a user as Permit shows it: with ids without dashes,
// whatever form it got, and with the domain of the address in small letters.
func asShown(body map[string]any) map[string]any {
	body = maps.Clone(body)
	for _, field := range []string{"role_id", "tenant_id", "resource_instance_id"} {
		if id, err := uuid.Parse(text(body[field])); err == nil {
			body[field] = strings.ReplaceAll(id.String(), "-", "")
		}
	}
	address := text(body["email"])
	domain := strings.LastIndex(address, "@") + 1
	body["email"] = address[:domain] + strings.ToLower(address[domain:])
	return body
}

// generatedSet is how the key of a condition set begins that Permit makes for each role of tenants
// and each resource type. The rest is the key of that one.
const generatedSet = "__autogen_"

// sets returns the body of a rule with the keys of its two condition sets. Permit takes a role or a
// resource type in their place when there is no set with the key, or when is_role or is_resource
// say so.
func (r reader) sets(ctx context.Context, body map[string]any) (map[string]any, error) {
	body = maps.Clone(body)
	for _, name := range [][2]string{{"user_set", "is_role"}, {"resource_set", "is_resource"}} {
		sent := text(body[name[0]])
		keys := []string{sent, generatedSet + strings.TrimPrefix(sent, generatedSet)}
		if body[name[1]] == true {
			keys = keys[1:]
		}
		var set map[string]any
		for _, key := range keys {
			var err error
			set, err = r.called(ctx, "get_condition_set", map[string]any{"condition_set_id": key})
			if err != nil {
				return nil, err
			}
			if set != nil {
				break
			}
		}
		if set == nil {
			return nil, errGone
		}
		if text(set["key"]) == "" {
			return nil, badAnswer(r.write)
		}
		body[name[0]] = set["key"]
	}
	return body, nil
}

// taken returns a body as Permit takes it, for the writes that have a rule of their own.
func (r reader) taken(ctx context.Context, before, body map[string]any) (map[string]any, error) {
	switch r.write.ID {
	case "assign_user_to_group":
		if before == nil {
			return r.newMember(ctx)
		}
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
	case "approve_user_invite":
		return approved(before, body)
	case "create_condition_set", "update_condition_set":
		body = maps.Clone(body)
		for _, field := range []string{"parent_id", "resource_id"} {
			if body[field] == nil {
				continue
			}
			id, err := uuid.Parse(text(body[field]))
			// Permit takes the type of users for every user set, whatever the body names.
			if err != nil || field == "resource_id" && body["type"] != "resourceset" {
				return nil, errSetID
			}
			// Permit answers with an id without dashes, whatever form it got.
			body[field] = strings.ReplaceAll(id.String(), "-", "")
		}
	case "create_organization_members":
		if len(asList(body["permissions"])) == 0 {
			return nil, errNoAccess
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

// keepRules returns the body of an update of a role, or of a type with its roles, with the derived
// role rules that are there already as they are: Permit does not change their when. known is the
// role or the type as a plan shows it.
func keepRules(known, body map[string]any) map[string]any {
	body = maps.Clone(body)
	granted, _ := body["granted_to"].(map[string]any)
	if rules, isSent := granted["users_with_role"].([]any); isSent {
		there, _ := at(known, "granted_to.users_with_role").([]any)
		rules = slices.Clone(rules)
		for i, rule := range rules {
			same := func(old any) bool { return sameRule(old, rule) }
			if old := slices.IndexFunc(there, same); old >= 0 {
				rules[i] = there[old]
			}
		}
		granted = maps.Clone(granted)
		granted["users_with_role"], body["granted_to"] = rules, granted
	}
	if roles, isSent := body["roles"].(map[string]any); isSent {
		there, _ := known["roles"].(map[string]any)
		roles = maps.Clone(roles)
		for key, role := range roles {
			if role, isRole := role.(map[string]any); isRole {
				old, _ := there[key].(map[string]any)
				roles[key] = keepRules(old, role)
			}
		}
		body["roles"] = roles
	}
	return body
}

// sameRule reports whether two derived role rules are the same one for Permit, whatever their when.
func sameRule(one, other any) bool {
	a, _ := one.(map[string]any)
	b, _ := other.(map[string]any)
	return a["role"] == b["role"] && a["on_resource"] == b["on_resource"] &&
		a["linked_by_relation"] == b["linked_by_relation"]
}

// nested returns a body with what it has where the object has that. See Change.At and
// Change.Nested.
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
	if write.At != "" {
		body = within(write.At, body)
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

// isID reports whether Permit takes a text for an id.
func isID(text string) bool {
	_, is := idIn(text)
	return is
}

// idIn returns the characters of the id in a text, and whether Permit takes the text for one. It
// reads every one that Python's UUID does: that drops "urn:" and "uuid:", the braces around it and
// all dashes, and reads the 32 characters left as a number.
func idIn(text string) (string, bool) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "urn:", ""), "uuid:", "")
	text = strings.ReplaceAll(strings.Trim(text, "{}"), "-", "")
	return text, utf8.RuneCountInString(text) == 32 &&
		!strings.ContainsFunc(text, func(r rune) bool {
			return !unicode.IsDigit(r) && !unicode.IsSpace(r) && !unicode.IsControl(r) &&
				!strings.ContainsRune("abcdefABCDEFxX_+", r)
		})
}

// after returns the state that a write leaves behind. before is empty when the object is not there,
// and has no part that goes.
func after(write *catalog.Change, before, body map[string]any) map[string]any {
	if values, hasValues := body[write.List].(map[string]any); hasValues &&
		write.Objects != nil {
		return afterValues(write, before, values)
	}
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
		if write.Part != nil {
			return before
		}
	}
	return nil
}

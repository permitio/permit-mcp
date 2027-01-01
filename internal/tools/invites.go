package tools

import (
	"context"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// Why a write about an invite is refused before it is sent. Permit approves no invite whose role,
// tenant and resource instance do not belong together.
const (
	errInviteTenant = inputError("Permit has no tenant with the tenant_id of the invite. It has" +
		" to be an id that list_tenants shows, and not a key.")
	errInviteInstance = inputError("Permit has no resource instance with the resource_instance_id" +
		" of the invite in its tenant. It has to be an id that list_resource_instances_detailed" +
		" shows, and not a key, or null for a role in the whole tenant.")
	errInviteRole = inputError("Permit has no role with the role_id of the invite where it has to" +
		" be. An invite to a resource instance takes a role of the type of the instance, which" +
		" list_resource_roles shows, and any other invite a role that list_roles shows. It has to" +
		" be an id, and not a key.")
	errInviteApproved = inputError(
		"The invite is approved already, and Permit approves none twice." +
			" assign_role gives a user a role.",
	)
	errInviteEmail = inputError("The email in the body has to be that of the invite, which" +
		" get_user_invite shows.")
	errUserID = inputError("The key in the body is the id of a user who has another key. Send the" +
		" key, or Permit creates a second user.")
)

// What a plan says of the names that belong to an invite.
const (
	whatRole     = "the role that the invite gives"
	whatTenant   = "the tenant that the invite is for"
	whatInstance = "the only resource instance that the invite gives the role on"
	whatInvite   = "the invite, which gets the status approved and the key in the body"
	whatAddress  = "users with the address of the invite in their email, key or name. The role" +
		" goes to the user with the key in the body alone, who is created when there is none"
)

// access is what an invite gives, as Permit has it now. instance is nil when the invite is for the
// whole tenant.
type access struct{ role, tenant, instance map[string]any }

// access returns what an invite gives by the ids in it.
func (r reader) access(ctx context.Context, invite map[string]any) (access, error) {
	// found returns the object with the id that the invite has in field, or missing.
	found := func(
		field string, missing error, read string, names map[string]any,
	) (map[string]any, error) {
		object, err := r.called(ctx, read, names)
		if err == nil && object["id"] != invite[field] {
			// Permit finds an object by its key too, and takes only the id in an invite.
			err = missing
		}
		return object, err
	}
	var out access
	var err error
	out.tenant, err = found("tenant_id", errInviteTenant, "get_tenant",
		map[string]any{"tenant_id": invite["tenant_id"]})
	if err != nil {
		return access{}, err
	}
	read, names := "get_role", map[string]any{"role_id": invite["role_id"]}
	if id := invite["resource_instance_id"]; id != nil {
		out.instance, err = found("resource_instance_id", errInviteInstance,
			"get_resource_instance", map[string]any{"instance_id": id})
		if err != nil {
			return access{}, err
		}
		if out.instance["tenant_id"] != invite["tenant_id"] {
			return access{}, errInviteInstance
		}
		read, names["resource_id"] = "get_resource_role", out.instance["resource_id"]
	}
	if out.role, err = found("role_id", errInviteRole, read, names); err != nil {
		return access{}, err
	}
	if out.instance != nil {
		// Permit shows the type of an instance by its id when somebody created the instance so.
		out.instance["resource"] = out.role["resource"]
	}
	return out, nil
}

// named returns what a plan shows of it.
func (a access) named() []alongList {
	lists := []alongList{
		oneShown(whatRole, a.role, "id", "key", "name", "resource"),
		oneShown(whatTenant, a.tenant, "id", "key", "name"),
	}
	if a.instance != nil {
		lists = append(lists, oneShown(whatInstance, a.instance, "id", "key", "resource"))
	}
	return lists
}

// oneShown returns a list of one object with some of its fields. what says what happens to it.
func oneShown(what string, object map[string]any, show ...string) alongList {
	picked, _ := newFields(show).pick([]any{object})
	items, _ := picked.([]any)
	return alongList{what: what, explains: true, items: items}
}

// approval returns the reader for the user whom the approval of an invite creates or changes. Its
// body is what a write of that user would have, with the role in role_assignments. It also returns
// what a plan shows beside the user: what the invite gives, the invite itself, and who else could
// be meant.
func (r reader) approval(ctx context.Context, body map[string]any) (reader, []alongList, error) {
	invite, err := r.called(ctx, "get_user_invite", nil)
	switch {
	case err != nil:
		return r, nil, err
	case invite == nil:
		return r, nil, errGone
	case invite["status"] == "approved":
		return r, nil, errInviteApproved
	case asShown(body)["email"] != invite["email"]:
		return r, nil, errInviteEmail
	}
	gives, err := r.access(ctx, invite)
	if err != nil {
		return r, nil, err
	}
	assignment := map[string]any{"role": gives.role["key"], "tenant": gives.tenant["key"]}
	if gives.instance != nil {
		assignment["resource_instance"] = text(gives.instance["resource"]) + ":" +
			text(gives.instance["key"])
	}
	r = r.forItem(map[string]any{
		"key": body["key"], "email": invite["email"], "attributes": body["attributes"],
		"first_name": invite["first_name"], "last_name": invite["last_name"],
		"role_assignments": []any{assignment},
	})
	// It is added to the roles of the user, as one in the body of replace_user is.
	r.write.Change.Adds = []string{"role_assignments"}
	others, err := r.along(ctx, catalog.Along{
		What: whatAddress, Explains: true, Read: "list_users",
		With: map[string]any{"search": catalog.From("body.email")},
		Show: []string{"id", "key", "email"},
	}, nil)
	return r, append(gives.named(),
		oneShown(whatInvite, invite, "id", "email", "key", "status"), others), err
}

// approved returns what the approval of an invite changes about a user. before is nil when there is
// none. Permit gives a user who has another address the one of the invite and the attributes in the
// body, unless these are empty. Otherwise it leaves the user as they are.
func approved(before, body map[string]any) (map[string]any, error) {
	if before == nil {
		return body, nil
	}
	if before["key"] != body["key"] {
		return nil, errUserID
	}
	changed := map[string]any{"role_assignments": body["role_assignments"]}
	if before["email"] != body["email"] {
		changed["email"] = body["email"]
		if !isEmpty(body["attributes"]) {
			changed["attributes"] = body["attributes"]
		}
	}
	return changed, nil
}

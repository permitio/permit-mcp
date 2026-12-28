package eval

// The invented world of the evaluation. The stand-ins answer from it, and the tasks name what is in
// it. Nothing in it is real.

// Object is a thing that has an id and a key. A model can name it by either.
type Object struct{ ID, Key, Name string }

// Project is a project with its environments.
type Project struct {
	Object
	Environments []Object
}

// Resource is a resource type of the policy, with its actions and the roles on single instances.
type Resource struct {
	Object
	Actions []string
	Roles   []Object
}

// Person is a user of the application, or a member who works in Permit itself.
type Person struct {
	Object
	Email string
}

// id returns an id of the world. kind is the digit of one sort of thing and n numbers it.
func id(kind byte, n int) string {
	const digits = "0123456789abcdef"
	return "0e000000-000" + string(kind) + "-4000-8000-0000000000" +
		string([]byte{digits[n>>4&0xf], digits[n&0xf]})
}

var (
	// Organization is the one that the API key of the run is for.
	Organization = Object{id('1', 1), "example-org", "Example Org"}

	// Projects are the projects of the organization.
	Projects = []Project{
		{
			Object: Object{id('2', 1), "shop", "Shop"},
			Environments: []Object{
				{id('3', 1), "dev", "Development"}, {id('3', 2), "prod", "Production"},
			},
		},
		{
			Object: Object{id('2', 2), "helpdesk", "Helpdesk"},
			Environments: []Object{
				{id('3', 3), "dev", "Development"}, {id('3', 4), "prod", "Production"},
			},
		},
	}

	// Tenants are the tenants of each environment.
	Tenants = []Object{
		{id('4', 1), "blue-harbor", "Blue Harbor"},
		{id('4', 2), "red-maple", "Red Maple"},
		{id('4', 3), "default", "Default Tenant"},
	}

	// Users are the users of the application.
	Users = []Person{
		{Object{id('5', 1), "dana", "Dana"}, "dana@example.test"},
		{Object{id('5', 2), "kim", "Kim"}, "kim@example.test"},
		{Object{id('5', 3), "lee", "Lee"}, "lee@example.test"},
		{Object{id('5', 4), "noor", "Noor"}, "noor@example.test"},
	}

	// Members are the people who work in Permit itself.
	Members = []Person{
		{Object{id('6', 1), "avery", "Avery"}, "avery@example.test"},
		{Object{id('6', 2), "robin", "Robin"}, "robin@example.test"},
	}

	// Resources are the resource types of the policy.
	Resources = []Resource{
		{
			Object:  Object{id('7', 1), "invoice", "Invoice"},
			Actions: []string{"read", "create", "approve", "delete"},
		},
		{
			Object:  Object{id('7', 2), "document", "Document"},
			Actions: []string{"read", "edit", "share"},
			Roles: []Object{
				{id('8', 1), "owner", "Owner"}, {id('8', 2), "reviewer", "Reviewer"},
			},
		},
		{
			Object:  Object{id('7', 3), "folder", "Folder"},
			Actions: []string{"read", "manage"},
			Roles:   []Object{{id('8', 3), "manager", "Manager"}},
		},
		{
			Object:  Object{id('7', 4), "team", "Team"},
			Actions: []string{"read", "manage"},
			Roles:   []Object{{id('8', 4), "member", "Member"}},
		},
	}

	// Roles are the roles that a user has in a whole tenant.
	Roles = []Object{
		{id('9', 1), "viewer", "Viewer"},
		{id('9', 2), "editor", "Editor"},
		{id('9', 3), "finance-admin", "Finance Admin"},
	}

	// Instances are single objects of the resource types. Their keys are type:key.
	Instances = []Object{
		{id('a', 1), "document:q3-plan", "Q3 plan"},
		{id('a', 2), "folder:finance", "Finance folder"},
		{id('a', 3), "invoice:inv-1001", "Invoice 1001"},
		{id('a', 4), "team:accounting", "Accounting"},
	}

	// Relations are the relations that resource types can have, such as parent from folder to
	// document.
	Relations = []Object{{id('b', 1), "parent", "Parent"}}

	// Attributes are the attributes of users and of resource types.
	Attributes = []Object{
		{id('c', 1), "region", "Region"},
		{id('c', 2), "confidentiality", "Confidentiality"},
	}

	// ConditionSets are a user set and a resource set.
	ConditionSets = []Object{
		{id('d', 1), "contractors", "Contractors"},
		{id('d', 2), "confidential-documents", "Confidential documents"},
	}
)

// The things of the world that there is one of.
var (
	// PolicyGuardScope is the scope of policy guards of the organization.
	PolicyGuardScope = Object{id('e', 1), "shared-guardrails", "Shared guardrails"}
	// PolicyRepo is the policy repository of the projects.
	PolicyRepo = Object{id('e', 2), "policy-repo", "Policy repository"}
	// ElementsConfig is the one Elements component.
	ElementsConfig = Object{id('e', 3), "user-management", "User management"}
	// ProxyConfig is the one proxy config.
	ProxyConfig = Object{id('e', 4), "billing-proxy", "Billing proxy"}
	// PDPConfig is the one PDP configuration.
	PDPConfig = Object{id('e', 5), "main-pdp", "Main PDP"}
	// Invite is the one open invite.
	Invite = Person{Object{id('e', 6), "sam", "Sam"}, "sam@example.test"}
)

// Aliases maps each id of the world to the key that names the same thing, so that the scorer takes
// either. An environment key such as "dev" stands for several ids. The instances are left out: the
// operations on groups take the key of one only, and find nothing for its id.
func Aliases() map[string]string {
	found := map[string]string{}
	add := func(objects ...Object) {
		for _, object := range objects {
			found[object.ID] = object.Key
		}
	}
	add(Organization, PolicyGuardScope, PolicyRepo, ElementsConfig, ProxyConfig, PDPConfig)
	add(Invite.Object)
	for _, group := range [][]Object{
		Tenants, Roles, Relations, Attributes, ConditionSets,
	} {
		add(group...)
	}
	for _, project := range Projects {
		add(project.Object)
		add(project.Environments...)
	}
	for _, resource := range Resources {
		add(resource.Object)
		add(resource.Roles...)
	}
	for _, people := range [][]Person{Users, Members} {
		for _, person := range people {
			add(person.Object)
		}
	}
	return found
}

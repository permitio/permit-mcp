# Security model

This page is for whoever has to decide whether agents may use Permit through this server. It says who
a call acts as, what narrows it, what a change has to go through, what the server never does, and
what it cannot protect against.

- [Who a call acts as](#who-a-call-acts-as)
- [What narrows a call](#what-narrows-a-call)
- [What no tool offers](#what-no-tool-offers)
- [What a plan guarantees](#what-a-plan-guarantees)
- [Who is asked to confirm](#who-is-asked-to-confirm)
- [Where data and secrets go](#where-data-and-secrets-go)
- [Known limits](#known-limits)

## Who a call acts as

No tool takes who to act as. The model cannot choose it, and neither can text that it reads. The
`user` of the decision tools is whom a question is about.

**Over HTTP**, a call acts as the member of Permit who signed in at your identity provider:

1. The MCP client sends an access token that the provider made for this server. The server checks its
   signature, issuer, audience, type and end, and takes the member from it. It refuses a token that
   is good for the Permit API too, and one of an app that is not on [the list of
   apps](operating.md#only-through-the-gateway), if there is one.
2. The server has the provider exchange that token for one for the Permit API, with the same member
   in it. The Permit API never gets the first token, and the client never sees the second.
3. The Permit API says who the member is and which organizations they have access to. Every call
   that needs Permit asks it again, and a call works in one of those organizations only. The agent
   chooses which one in each call.

A sign-in cannot be limited to one organization, project or environment. It reaches all that the
member can reach, production too. To limit that, sign in as a member with less access.

**Over stdio**, there is no sign-in. Every call acts with the API key that the server was started
with, and can do what that key can. The MCP client has the key too: an agent that can run commands
or read files on that computer can take it and call Permit without this server. Then nothing else on
this page holds, and only what the key can do limits the agent. So use the key of one environment,
and none that you cannot afford to lose.

A **Permit superuser** can only read here, and only in organizations that they have a grant in. With
a grant of any kind they can read all of such an organization that a tool offers. The server sends no
change for them.

## What narrows a call

Each of these can only take something away from what the member or the API key can do at Permit:

- **Permissions at Permit.** The Permit API decides what a member or an API key may do. This server
  grants nothing. What a superuser may do is decided here, as above.
- **Apps.** Over HTTP, whoever runs the server can [name the only apps whose tokens it
  accepts](operating.md#only-through-the-gateway), such as the one of a gateway. Without that list it
  accepts the tokens of every app that your identity provider issues them to.
- **Scopes.** Over HTTP, a token has to grant the scope of what a call does. A token with
  `permit:read` alone cannot change anything. But the client can ask your identity provider for more
  scopes, and the provider may give those that the member allowed before without asking again, as
  Keycloak does. To rule a scope out, do not offer it there. The page for whoever runs the server
  [lists the scopes](operating.md#scopes). An API key has none, so over stdio every tool is there,
  and only what the key can do narrows them.
- **Tiers.** Every operation has a tier, which decides the scope that it needs and the tool that
  applies it. So an MCP client that lets a person allow tools one by one can allow one tier and not
  another. The [tool reference](tools.md) has the scope of every operation.
- **How the server is run.** Over HTTP it has no tool that changes anything until whoever runs it
  [turns changes on](operating.md#turning-on-changes). Over stdio changes are always on, and only a
  key with less access prevents them.
- **Switches.** Over HTTP, whoever runs the server can [turn changes off, say which organizations may
  use it, and block an organization or a member](operating.md#switches) while it runs. That is a switch
  for operators and replaces neither permissions nor scopes: `whoami`, `search_operations` and
  `describe_operation` still answer a member of an organization that is blocked or not listed. A member
  who is blocked gets nothing of any organization from a tool here, and keeps what they can do at Permit.
- **MCP turned on.** Over HTTP, whoever runs the server can [serve only organizations that have MCP
  turned on](operating.md#only-where-mcp-is-turned-on) at Permit. An owner decides that there, and no
  tool of this server can turn it on or off. In any other organization `whoami` says that it is off, and
  every other tool that works in an organization refuses. Permit is asked on every call, and again right
  before a change.
- **Limits.** The calls of each member and of each organization [are counted](operating.md#limits),
  and the memory for the answers of all calls [is limited](operating.md#memory).

The scopes are no line between giving access and taking it away. `permit:data:write` can give a user
a role on an object, which ends the roles that they have there through a derived role rule when the
rule is set so. It can also make an open invite one for somebody else. `permit:policy:write` can
change the conditions of a user set, and so who is in it.
`permit:delete` is for operations that delete an object, take away an assignment, or replace what is
there as a whole, such as the permissions of a role or the attributes of a user. But `permit:admin`
alone is enough to delete a whole project or environment with everything in it, to remove a member
or a policy guard, and to give any person access to your Permit organization.

## What no tool offers

An operation is offered only when somebody decided so, and wrote down which fields of the answer are
shown. The others are listed, each with its reason, in the [tool
reference](tools.md#what-no-tool-offers). In short, through this server an agent cannot:

- see an API key, or any other secret that Permit keeps;
- make, replace or delete an API key by itself. Permit makes one with each new environment, and the
  keys of an environment or a project stop working when it is deleted;
- change a PDP or its configuration, a repository of policy, or which repository a project uses, by
  itself. When a project uses a repository, Permit [writes the policy
  there](https://docs.permit.io/integrations/gitops/overview), so a change of the policy ends up in
  it. Deleting an environment also deletes its PDP configurations, and its branch in the repository
  when the repository is set up so. An update of an environment can change which branch has its
  policy;
- act as an end user of your application, such as to ask for access or to approve a request;
- change the settings of an organization, or delete one;
- start an export of an organization, or read the bodies of past requests, which can hold secrets. It
  can still read the data page by page, as far as the member may.

`plan_change` also refuses arguments of operations that it does offer: those that would decide whose
tokens sign users in to Elements (`jwks`), name the person who invites a member, or copy into an
environment that is there. It takes the address of a new member only as in `name@example.com`, and
does not take `me` for a member.

## What a plan guarantees

A change takes two calls. `plan_change` sends nothing but reads and shows what would change. A second
tool applies that plan. Between the two, the server keeps nothing: the plan id is signed, and holds
what the plan was made from.

- **What is applied is what was planned.** The id is valid for five minutes, for the same caller,
  organization, operation and arguments. Another member cannot use it.
- **It is applied once.** The server uses up the id before it sends the change, and sends the change
  once. It never repeats it, not even when no answer comes.
- **It is applied to what was looked up.** The server reads the same things from Permit again, and
  refuses when they are not those of the plan any more. The write goes to the id of the project and
  the environment, or of the policy guard, also when the arguments have a key.
- **Every change of a field that this server shows is shown.** There is no plan id when nothing
  would change, or when some change was too long to show. A delete is the exception, as all of the
  object goes. Fields that are replaced and that it does not show, such as the settings of an
  environment, are in `not_compared`: look in Permit what they have now.
- **The result is read back.** The server reads the object after the write, and names what is not as
  planned, or says that it could not read it. When nobody knows whether Permit made the change, the
  result says so, as the change can still come later, and the record has the outcome `unknown`. The
  outcome `ok` means that Permit took the change.

A plan does **not** show or notice all that goes along with a change:

- For a change of one object, it looks up some of it, such as the assignments of a role that is
  deleted. It shows up to 20 of most kinds, and how many there are when Permit says so.
- For a change of many objects in one call, it looks up nothing of that.
- What Permit fills in where the arguments leave a field out, such as an id, a time or a default, is
  only in the result of the tool that applies the plan.
- `effects` says in words what else the operation does: which kinds of things go, not which ones or
  how many. The server does not notice when those change between the plan and the write.

## Who is asked to confirm

Before a change that matters, the server asks the person at the MCP client, with a form that the
client shows (MCP calls this elicitation). The server writes the question itself, from the plan, and
not the model: a warning when there is one, the operation, where it applies, what is lost, what else
changes and what goes along with it. Without a yes nothing is written, and the plan is not used up,
so the agent can ask again after a no.

A long change does not fit into the form. It then says that something is missing, and how much, or
only that there is more when Permit does not say how many. A yes counts for all of it. The result of
`plan_change` has every change of the object, except for a delete that is too long to show whole:
its `note` says how much is missing.

What happens depends on the change and on the client:

| The change | The client can show the form | It cannot |
| --- | --- | --- |
| What needs [`permit:delete`](operating.md#scopes), such as a delete, taking away an assignment or an update of a role or a user | The person confirms | Refused |
| Projects, environments, members and policy guards | The person confirms | Refused |
| The rest of the policy, and data that gives or takes access | The person confirms | Goes through without a question of the server |
| Other data | Nobody is asked | Nobody is asked |

For all but the last row, `confirmation` in the result of `plan_change` says beforehand which it
will be, and the [record](operating.md#logs-and-traces) of the call says whether the client answered
that a person confirmed.

A client cannot show the form when it does not say that it supports elicitation with forms, and:

- over HTTP when it uses the version 2025-11-25 of the protocol, in which the server has no way to
  ask;
- through the [Permit MCP Gateway](operating.md#through-the-permit-mcp-gateway), which does not pass
  the question on.

This is a check of what the model does, and not of the client. A client can answer without showing the
form to anybody, and the server cannot tell. A question can also name something by an id only, such as
a project that the member cannot see, and says so. For what goes through without a question of the
server, the plan tells the model to show it to the person and to wait for a yes, and a model can fail
to do that. So have the client ask before it calls an apply tool, too.

## Where data and secrets go

- **To the MCP client, and to its model.** What a tool answers with goes to whoever provides the
  model of the client. That includes the data of your users that the member may read, such as names,
  email addresses and attributes.
- **To Permit.** The server sends requests to the Permit API and to the PDP, and to no other place
  than your identity provider, your Valkey, your collector of traces and the keys of your gateway.
  All but those to the Valkey go through a proxy when one is set. The PDP is [Permit's cloud unless
  you set another](operating.md#settings). With a Permit API of your own you have to set it.
- **To the log**, which has [neither the input nor the result](operating.md#logs-and-traces) of a
  call.

The server writes nothing to disk. In memory it has the tokens for the Permit API, and the [API keys
of environments](operating.md#decisions) that the decision tools need. No tool shows either.

## Known limits

- **Text in the data can mislead a model.** Names, descriptions and attributes were written by
  people, some of whom may be your users. The server marks them as data and tells the model not to
  follow them, which is no guarantee. Give an agent no scope that it does not need.
- **Nothing here undoes a change.** The server keeps no copy of what it replaced or deleted. One
  plan can cover 50 objects, or a project with all that is in it. Try an agent in an environment for
  development first.
- **Some have to be trusted.** Whoever controls the server can act at Permit as every member who
  uses it, whatever scopes they signed in with. Whoever controls your identity provider can act as
  any member. A gateway in front gets the access tokens of its users.
- **A change by someone else can be overwritten.** The Permit API has no conditional writes. A change
  between the second read and the write is not noticed.
- **A new project or policy guard, and the removal of a member, can land in another organization**
  of whoever signed in. That needs them to lose their access to the organization of the plan in the
  moment before the write, as Permit then uses another one of theirs. The server asks Permit for the
  organization right before each write, and every other change has an id in it that only one
  organization has. When the answer to the write names another organization, the result says so, and
  the record has the outcome `unknown`. The answer to the removal of a member names none: a person
  who is in both organizations then loses the access to the wrong one, and the result does not say
  it.
- **A key can name another object by then.** A plan that creates something does not notice when a key
  in its arguments, such as that of a role, belongs to an object that was deleted and made again
  since.
- **A plan can be applied twice when Valkey loses its id**, within its five minutes and
  [under the conditions there](operating.md#valkey-and-plans).
- **A decision can be out of date, or incomplete.** A change reaches the PDP later, so for a while
  `check` and the other decision tools can answer from the old policy or data. The cloud PDP does not
  evaluate every kind of policy: the [settings](operating.md#settings) say which it leaves out.
- **Access ends late.** The server does not ask the identity provider whether a token was taken back:
  it works until it ends. When the provider withdraws a signing key, the server can trust it for up
  to 10 minutes more, and for up to an hour while it cannot fetch the keys. Who loses write access to
  an environment can [ask for decisions a little longer](operating.md#decisions).
- **Blocking a member stops an account, and not a human being.** Their id at Permit stops every login that
  Permit knows as this member, and the `sub` of a token stops one login. Somebody who makes another
  account at Permit is another member there. `search_operations` and `describe_operation` do not ask
  Permit who calls, so they still answer a login whose `sub` [is not blocked](operating.md#switches). They
  show only what operations there are. A call that is past the check goes on to its end.
- **The log does not say all that a change was about.** It names who, when, in which organization
  and which operation, and has the ids of the objects that the change finds there. It does not have
  what the arguments name by a key, such as the user, the role and the tenant of a new assignment.
  Over HTTP it names the client id, which several MCP clients can share. Over stdio it names nobody,
  and is only what the MCP client keeps of it. The [page on running the
  server](operating.md#logs-and-traces) has the details.
- **Permit's own API log does not say that an agent made a change.** The entry has the member or the
  API key, the IP address, the method and the path, as for any other request, and no field that names
  this server or the MCP client. The two logs share no id either: compare the time, the organization
  and the operation. Permit's log has no requests that only read.
- **A gateway in front adds no check here.** What the
  [Permit MCP Gateway](operating.md#through-the-permit-mcp-gateway) says of itself is recorded and
  decides nothing. The server also serves callers who come without the gateway, unless you [accept
  only the tokens of its app](operating.md#only-through-the-gateway) or your network keeps them out.
- **The list of apps is about tokens, not about who sends them.** A token says which app it was issued
  to. Somebody who gets hold of one that was issued to the gateway can use it without the gateway until
  it ends. At your identity provider, the client of the gateway has to need a secret, and may have only
  the grants for the authorization code and the refresh token, and only the redirect address of the
  gateway, as people could otherwise get a token of this client themselves.

[SECURITY.md](../SECURITY.md) says how to report a vulnerability.

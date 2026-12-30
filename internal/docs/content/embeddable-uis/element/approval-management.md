path: /embeddable-uis/element/approval-management/
title: Approval Management

# Approval Management

Embed the Approval Management element so reviewers can approve or deny operation approval requests inside your application. This page is for developers who add Permit Elements, the embeddable UI components, to an application that already uses the [Operation Approval element](/embeddable-uis/element/operation-approval/).

(Image: Approval Management element listing pending requests with Approve and Deny buttons)

## How approval management works

The Approval Management element lists the requests that users submit through an Operation Approval element.

1. When you create an Operation Approval element, Permit creates two roles on its resource: `_Reviewer_` and `_Approved_`.
2. Users who hold the `_Reviewer_` role on a request's resource instance see that request in the Approval Management element.
3. A reviewer approves or denies the request.
4. When a reviewer approves a request, Permit assigns the requesting user the `_Approved_` role on the request's resource instance. The user keeps the role until your application unassigns it. For an approval that counts once, unassign the role after the action.

For example, an employee in the marketing department wants to transfer money to an advertising supplier. The employee can't make the transfer without approval, so the employee requests it through the Operation Approval element. The marketing manager approves the transfer in the Approval Management element.

(Image: Operation approval flow: an employee requests approval for a bank transfer, a reviewer approves or denies the request in the Approval Management element)

## Prerequisites

- An [Operation Approval element](/embeddable-uis/element/operation-approval/), with reviewers assigned to its requests.
- JWKS or a backend login route set up for element login. See [Embed Permit Elements](/embeddable-uis/embedding-elements/).

## Create the element

### 1. Start a new Approval Management element

In the [Elements](https://app.permit.io/elements) screen, under **Approval Management**, click **Create Element**.

(Image: Elements screen with the Create Element button under Approval Management)

### 2. Name the element

Enter a name for the element, and click **Create**.

(Image: Approval Management element form before creation)

## Customize the element

In the element form, you can:

- Change the background color and the button colors
- Show or hide the requesting user's email, the request reason, and the request date and time

(Image: Approval Management element form with color and display settings)

## Show the element in your application

Log the reviewer in and mount the element with the `@permitio/permit-js` package, as in [Log the user in and show the element](/embeddable-uis/embedding-elements/#client-side-login-method-using-frontendonly). For this element, pass these options to `mount()`:

```ts
permit.elements.mount(container, { element: "<ELEMENT_KEY>", envId: "<YOUR_ENV_ID>" });
```

**Generate Code** on the element's page shows `<ELEMENT_KEY>` and `<YOUR_ENV_ID>` in the iframe `src`: `https://embed.permit.io/<ELEMENT_KEY>?envId=<YOUR_ENV_ID>`.

For the login methods that use a backend route, see [Log users in to Permit Elements](/embeddable-uis/element-login/).

## Verify the element

1. Submit a request through the Operation Approval element, and assign a reviewer to the request's resource instance.
2. Sign in to your application as the reviewer, and open the page with the Approval Management element. The request appears in the list.
3. Click **Approve**. In the Permit dashboard, open **Directory**. The requesting user has the `_Approved_` role on the resource instance, and keeps it until you unassign it.

## Next steps

- [Operation Approval API](/api/elements/operation_approval/): review operation approvals from your own interface.
- [Configure webhooks](/embeddable-uis/webhooks/#operation-approval-webhook): get notified when a request is approved or denied.

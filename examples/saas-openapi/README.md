# Salesforce and Zendesk

Copy `specs/salesforce.yaml` and `specs/zendesk.yaml` into the same specs directory in your DeepORG project. Add these entries under the existing `sources` list. Use the Salesforce instance URL with your chosen REST API version and your Zendesk tenant URL. Supply the two OAuth access tokens through the environment. These examples use an integration account for each provider.

```yaml
sources:
  - name: salesforce_api
    kind: api
    specs_dir: specs
    capabilities:
      api.read: true
      api.write: false
    specs:
      salesforce:
        base_url: ${SALESFORCE_REST_URL}
        auth:
          scheme: bearer
          token: ${SALESFORCE_ACCESS_TOKEN}
        joins:
          getSalesforceAccount:
            parent_table: accounts
            parent_column: salesforce_account_id
            param: record_id
            expose_as: salesforce_account
        operations:
          getSalesforceOpportunity:
            expose_as: salesforce_opportunity

  - name: zendesk_api
    kind: api
    specs_dir: specs
    capabilities:
      api.read: true
      api.write: false
    specs:
      zendesk:
        base_url: ${ZENDESK_URL}
        auth:
          scheme: bearer
          token: ${ZENDESK_ACCESS_TOKEN}
        joins:
          listZendeskOrganizationTickets:
            parent_table: accounts
            parent_column: zendesk_organization_id
            param: organization_id
            expose_as: zendesk_tickets
        operations:
          listZendeskOrganizationTickets:
            result_path: tickets
            next_page_path: links.next
            max_pages: 20
            defaults:
              "page[size]": "100"
```

Set `SALESFORCE_REST_URL` to a URL such as `https://your-org.my.salesforce.com/services/data/v65.0`. Set `ZENDESK_URL` to a URL such as `https://your-org.zendesk.com`. Point each join at your actual account table and ID column. Add any Salesforce custom fields you want to select to the corresponding response schema in the local spec.

```graphql
query AccountSupport($id: ID!) {
  accounts(id: $id) {
    id
    salesforce_account {
      Id
      Name
      OwnerId
    }
    zendesk_tickets(where: { status: { eq: "open" } }, order_by: { id: asc }) {
      id
      subject
      priority
    }
  }
}
```

DeepORG fetches the Zendesk pages before filtering or sorting the tickets. If the operation exceeds its page, response-size, or timeout limit, the field returns a GraphQL error. Use source and role policies to restrict which DeepORG users can read these fields with the integration credentials.

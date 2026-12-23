# Hosting the Kamacu website

**Hosting decision · 23 December 2026**

**We chose B, serving [the website](../website/) from the existing Cloud Run
service at [kamacu.dev](https://kamacu.dev/).** Before the move, the domain
already had a Google-managed certificate. Checks returned 404 at `/`, 200 at
`/s/` and 401 for an unauthenticated `GET /v1/account`. Only the homepage and
its assets needed new routes.

The sharing client uses one HTTPS origin for both the viewer and API and rejects
API redirects. A link looks like `/s/#<token>`. The browser requests `/s/`, then
the viewer posts the secret to `/open` and loads files under `/v/`. Reserve all
three routes and `/v1/*`. DNS alone cannot send different paths to different hosts.

## Options

Costs are incremental USD estimates. Existing registration, DNS and sharing costs continue.

| Option | Cost and effort | Effect on sharing and releases |
| --- | --- | --- |
| A. [GitHub Pages](https://docs.github.com/en/pages/configuring-a-custom-domain-for-your-github-pages-site/managing-a-custom-domain-for-your-github-pages-site) | $0 extra for this public repo. Low effort for `www`. | Keep Actions and enable HTTPS. Pointing the apex at Pages would break sharing. A `www` CNAME to `jordeu.github.io` still needs a redirect at `/` on Cloud Run and changes the visible URL. |
| **B. [Existing Cloud Run service](https://cloud.google.com/run/pricing)** | No new fixed fee. Medium effort across two repos. Requests, compute and transfer are metered. | Preserves URLs and TLS. Website updates require a new service revision. Traffic spikes and bad releases can affect sharing too. |
| C. Separate Google hosting | Medium to high effort. [Firebase Hosting](https://firebase.google.com/docs/hosting/usage-quotas-pricing) includes 10 GB/month of transfer, then $0.15/GB on Blaze. A second Cloud Run container is usage-based. [Storage with an HTTPS load balancer](https://cloud.google.com/load-balancing/pricing) starts around $18.25/month for forwarding rules alone. | Independent site releases. Moving the viewer and API together to `share.kamacu.dev` needs new DNS, TLS and client defaults plus continued support for existing apex URLs. Separate API and viewer hosts require a protocol change. |

For scale, 10,000 uncached downloads of all 3.4 MB of site files would transfer
about 32 GiB, or roughly [$3.84 to Europe](https://cloud.google.com/vpc/network-pricing)
before allowances, plus any compute and request charges.

[Direct Cloud Run domain mapping](https://docs.cloud.google.com/run/docs/mapping-custom-domains)
is in preview. Google advises against it for production. Reusing the live mapping
avoids a DNS cutover now. For independent releases with the same URLs, a load
balancer can route by path. Proxying sharing through Firebase would impose a
[60-second timeout](https://firebase.google.com/docs/hosting/cloud-run)
on uploads that the client allows 100 seconds to finish.

See [website operations](operations.md#publish-the-website) for DNS, rollout,
the legacy Pages redirect and rollback.

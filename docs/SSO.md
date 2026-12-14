# Single sign-on (OIDC)

Your team can sign in to the Lelu dashboard with your identity provider
(IdP) over OpenID Connect. The same settings map OIDC bearer tokens to roles
on the Platform API. For how Lelu's runtime authorization engine fits alongside
your IdP, workload identity (SPIFFE, cloud OIDC, secret brokers) and policy
engines (OPA/Rego, Cedar), see [IDENTITY_STACK.md](IDENTITY_STACK.md).

**Not supported yet:** SAML and SCIM. Accounts are created when someone first
signs in (just-in-time provisioning), not pushed from your directory, and are
not removed or disabled when someone leaves it. Remove a departed user's
access at your IdP; their next sign-in fails, and you can delete the account
in Lelu. Sessions already open stay valid until they expire (7 days) or the
user signs out.

## How sign-in works

1. The user clicks **Continue with SSO** on `/login`.
2. `GET /api/auth/sso` reads the IdP's discovery document and redirects to its
   authorization endpoint with a `state`, a `nonce` and a PKCE `S256`
   challenge. The state, nonce, PKCE verifier and return path go in an
   HMAC-signed, `httpOnly` cookie scoped to `/api/auth/sso` that expires
   after 10 minutes.
3. The IdP signs the user in and redirects to
   `<NEXT_PUBLIC_BASE_URL>/api/auth/sso/callback`.
4. The callback checks the cookie's signature and expiry, and the `state`.
   It exchanges the code with the PKCE verifier, then verifies the ID token:
   - the signature, against the IdP's JWKS (RSA, RSA-PSS or ECDSA only, never
     `none` or HMAC);
   - the issuer, the audience (and `azp` when there are several audiences);
   - `exp`, `iat` and `nbf`, with a clock skew of
     `LELU_SSO_CLOCK_SKEW_SECONDS`;
   - the nonce.
5. The claims are mapped to a user and a role (below), and a normal Lelu
   session starts. The flow cookie is cleared on every outcome, so a flow can
   be completed once.

The flow runs in the dashboard (Next.js), not the Go Platform API, because the
dashboard owns users and sessions (`lelu_users`, `lelu_sessions`). Tokens
from the IdP are never stored or logged; only the user's `sub`, email, groups
and role are kept, in `lelu_sso_identities`.

## Who the user is

- **Identity:** the issuer and the ID token's `sub`. An identity seen before
  always signs in to the same Lelu account, even if its email changes.
- **First sign-in:**
  - The IdP must vouch for the email. Either it sends `email_verified: true`,
    or the email's domain is in `LELU_SSO_ALLOWED_DOMAINS`. Microsoft Entra
    ID sends no `email_verified`, so list your domains.
  - If a Lelu account has that email, the identity is linked to it.
  - Otherwise an account is created, unless `LELU_SSO_JIT=false`. With JIT
    off, only people who already have an account can sign in.
- **Role:** from the groups claim (`LELU_SSO_GROUPS_CLAIM`, default
  `groups`). The highest role among the user's mapped groups wins. Users in
  no mapped group get `LELU_SSO_DEFAULT_ROLE`, or are refused if it is
  `none`. The role is refreshed at every sign-in.

| Role | Dashboard | Platform API (OIDC bearer tokens) |
|---|---|---|
| `admin` | Admin pages (as for `ADMIN_EMAILS`) | Everything, including changing policies and ingesting audit events |
| `reviewer` | Normal access | Read policies and audit |
| `member` | Normal access | Read policies and audit |

The dashboard stores `reviewer` and reports it from `/api/auth/me`, but no
dashboard page treats it differently yet.

## SSO required

`LELU_SSO_REQUIRED=true` makes your IdP the only way in for the domains in
`LELU_SSO_ALLOWED_DOMAINS`. For those emails:
- password sign-in is refused (`SSO_REQUIRED`);
- registration with a password is refused;
- Google and GitHub sign-in are refused.

Other domains are unaffected. Sessions that were already open stay valid
until they expire.

## Configuration

Set these on the dashboard. The Platform API reads the same `LELU_SSO_*`
names for role mapping, plus `OIDC_ISSUER_URL` and `OIDC_AUDIENCE`.

| Variable | Default | Meaning |
|---|---|---|
| `LELU_SSO_ISSUER` | (unset: SSO off) | Issuer URL, exactly as in the IdP's discovery document. Must be https (http only for localhost) |
| `LELU_SSO_CLIENT_ID` | required | Client (application) ID |
| `LELU_SSO_CLIENT_SECRET` | empty | Client secret. Leave empty for a public client using PKCE only |
| `LELU_SSO_TOKEN_AUTH` | `client_secret_post` | Or `client_secret_basic` |
| `LELU_SSO_SCOPES` | `openid email profile` | Add `groups` for providers that need it (Okta, Keycloak) |
| `LELU_SSO_GROUPS_CLAIM` | `groups` | Claim with groups or app roles, for example `roles` |
| `LELU_SSO_GROUP_ROLES` | empty | `group:role,...`, roles `admin`, `reviewer`, `member`. Commas separate entries, so a group name can't contain one (use names, not LDAP DNs) |
| `LELU_SSO_DEFAULT_ROLE` | `member` | Role for users in no mapped group; `none` refuses them |
| `LELU_SSO_ALLOWED_DOMAINS` | empty (any) | Email domains allowed to sign in, and that the IdP vouches for |
| `LELU_SSO_JIT` | `true` | Create an account at first sign-in |
| `LELU_SSO_REQUIRED` | `false` | Refuse other sign-in methods for the allowed domains. Needs `LELU_SSO_ALLOWED_DOMAINS` |
| `LELU_SSO_IDP_LOGOUT` | `false` | On logout, also send the user to the IdP's `end_session_endpoint` |
| `LELU_SSO_CLOCK_SKEW_SECONDS` | `60` | Tolerance on `exp`, `iat` and `nbf` (0–600) |
| `LELU_SSO_LABEL` | `Continue with SSO` | Button text on the login page |

A setting that is set but invalid (an unknown role, a malformed mapping) makes
the SSO routes fail with an error in the server log, rather than running with
looser access. `JWT_SECRET` and `NEXT_PUBLIC_BASE_URL` must be set, as for the
rest of the dashboard.

On the Platform API, OIDC bearer tokens get a role only when
`LELU_SSO_GROUP_ROLES` is set. Without it, every valid token keeps the full
access it had before role mapping existed. The API key and trusted-header mode
are unchanged.

## Provider setup

In every case, register the redirect URI
`<NEXT_PUBLIC_BASE_URL>/api/auth/sso/callback` (for example
`https://lelu.acme.com/api/auth/sso/callback`) and, if you use IdP logout, the
post-logout redirect URI `<NEXT_PUBLIC_BASE_URL>/login`.

### Okta

1. **Applications → Create App Integration → OIDC → Web Application.**
   Grant type: Authorization Code. Sign-in redirect URI as above.
2. Under **Sign On → OpenID Connect ID Token**, set the **Groups claim**:
   name `groups`, filter "Matches regex" `lelu-.*` (or the groups you use).
3. Settings:
   ```
   LELU_SSO_ISSUER=https://<your-org>.okta.com          # or your custom authorization server
   LELU_SSO_CLIENT_ID=<client id>
   LELU_SSO_CLIENT_SECRET=<client secret>
   LELU_SSO_SCOPES=openid email profile groups
   LELU_SSO_GROUP_ROLES=lelu-admins:admin,lelu-reviewers:reviewer
   ```

### Microsoft Entra ID

1. **App registrations → New registration.** Redirect URI (Web) as above.
2. **Certificates & secrets → New client secret.**
3. Roles: either **Token configuration → Add groups claim** (security groups,
   emitted as object IDs), or define **App roles** and assign them. App roles
   are easier to read and avoid the groups "overage" limit (over 200 groups,
   Entra leaves the `groups` claim out).
4. **Token configuration → Add optional claim → ID → email**, so `email` is
   present.
5. Settings:
   ```
   LELU_SSO_ISSUER=https://login.microsoftonline.com/<tenant id>/v2.0
   LELU_SSO_CLIENT_ID=<application (client) id>
   LELU_SSO_CLIENT_SECRET=<secret value>
   LELU_SSO_GROUPS_CLAIM=roles                          # app roles; "groups" for group object IDs
   LELU_SSO_GROUP_ROLES=Lelu.Admin:admin,Lelu.Reviewer:reviewer
   LELU_SSO_ALLOWED_DOMAINS=acme.com                    # Entra sends no email_verified
   ```

### Google Workspace

1. **Google Cloud console → APIs & Services → Credentials → Create
   credentials → OAuth client ID → Web application.** Add the redirect URI.
   On the consent screen, choose **Internal** so only your Workspace can sign
   in.
2. Google ID tokens carry no groups. Use `LELU_SSO_DEFAULT_ROLE` for everyone
   and `ADMIN_EMAILS` for admins, or put a groups-aware IdP in front.
3. Settings:
   ```
   LELU_SSO_ISSUER=https://accounts.google.com
   LELU_SSO_CLIENT_ID=<client id>.apps.googleusercontent.com
   LELU_SSO_CLIENT_SECRET=<client secret>
   LELU_SSO_ALLOWED_DOMAINS=acme.com
   ```
   This is separate from the built-in "Continue with Google" button, which
   accepts any Google account.

### Keycloak

1. **Clients → Create client → OpenID Connect**, Client authentication on.
   Valid redirect URI as above.
2. **Client scopes → `<client>-dedicated` → Add mapper → By configuration →
   Group Membership**: token claim name `groups`, Full group path off, Add to
   ID token on.
3. Settings:
   ```
   LELU_SSO_ISSUER=https://keycloak.acme.com/realms/<realm>
   LELU_SSO_CLIENT_ID=lelu-dashboard
   LELU_SSO_CLIENT_SECRET=<credentials tab>
   LELU_SSO_GROUP_ROLES=lelu-admins:admin,lelu-reviewers:reviewer
   ```

## Troubleshooting

The login page shows a message for each `?error=` code:

| Code | Meaning |
|---|---|
| `sso_expired`, `sso_invalid_state` | The flow took over 10 minutes, or the callback didn't come from this browser's sign-in |
| `sso_denied` | The IdP refused, or the user cancelled |
| `sso_invalid_token` | The ID token failed verification; the reason is in the server log |
| `sso_no_email` | The ID token has no `email` claim |
| `sso_domain_not_allowed` | The email's domain isn't in `LELU_SSO_ALLOWED_DOMAINS` |
| `sso_no_role` | No mapped group, and `LELU_SSO_DEFAULT_ROLE=none` |
| `sso_email_untrusted` | First sign-in, and the IdP didn't vouch for the email |
| `sso_not_provisioned` | `LELU_SSO_JIT=false` and no account has this email |
| `sso_required` | Google or GitHub sign-in for a domain that must use SSO |

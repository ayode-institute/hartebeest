<!--
© 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
SPDX-License-Identifier: MIT

Licensed under the MIT License. See LICENSE in the repository root.
https://ayode.institute
-->

# Contributing

Thank you for contributing. We welcome bug reports, documentation improvements,
and code changes.

## Code of conduct

Participation in this project is governed by the [Code of Conduct](CODE_OF_CONDUCT.md).
Report concerns privately to [support@ayode.institute](mailto:support@ayode.institute);
security issues go to [security@ayode.institute](mailto:security@ayode.institute).

## Discussing changes

Search existing issues and pull requests before opening a new one. For a bug,
describe the expected and actual behavior, reproduction steps, and relevant
environment details. Remove credentials, personal information, and confidential
data from examples and logs.

For a substantial feature or design change, open an issue to discuss the approach
before investing in a large implementation. `docs/design.md` records the route
planning design and the decisions still open; a proposal that changes a refusal in
that document should say which refusal it changes and why.

## Development

The project is Go only. `make check` runs formatting, vet, the test suite and the
catalog freshness check, and must pass before a pull request is ready:

```sh
make build   # builds bin/hartebeest
make check   # gofmt, go vet, go test, catalog freshness
make test    # the test suite alone
```

A packet's manifest declares a SHA-256 for every file it names, so editing a role
definition without rebuilding its packet makes `validate` refuse. Rebuild the
derived catalog whenever a role's `role.md`, its skills or the tree's
`tooling.json` changes:

```sh
bin/hartebeest catalog build --agents examples/roles --output examples/catalog.json
```

Tests use no paid inference and no network. Configuration fixtures are written to
temporary directories and use generic names and synthetic values; a new test that
needs an agent session must construct a loopback fixture instead of calling a
provider.

## Preparing a pull request

1. Create a branch for your change.
2. Follow the project's existing style and documented development setup.
3. Keep the change focused, and update relevant documentation.
4. Add or update tests when behavior changes, and run the applicable checks.
5. Open a pull request explaining the problem, the change, and how you verified it.
   Link relevant issues and disclose any checks you could not run.
6. Respond to review feedback and keep the pull request current as needed.

Use the project's README and development documentation for setup and test
commands. Do not include secrets, unrelated generated files, or confidential
material in your contribution.

## Copyright and licensing

This project uses the [MIT License](LICENSE). By submitting a contribution
for inclusion in the project, you agree to license that contribution under the
MIT License. You retain copyright in your contributions; this does not require
a copyright assignment.

Submit only material you have the right to contribute under these terms. If you
contribute on behalf of an employer or another organization, ensure you have its
authorization.

Preserve existing copyright and license notices. Add appropriate attribution for
new contributions without replacing another author's notice. Follow the project's
source-file header policy and use `SPDX-License-Identifier: MIT` for original
MIT-licensed source where comments are supported.

Identify third-party code or dependencies introduced by your change, including
their origin and license. Preserve their required notices, and flag licensing
questions for maintainers before inclusion. Do not label third-party material as
MIT unless its license permits that treatment.

## Reporting security issues

Follow the project's `SECURITY.md` when available. Do not post exploit details,
credentials, or sensitive vulnerability information in a public issue. If no
private reporting channel is documented, ask maintainers to provide one without
including sensitive details.

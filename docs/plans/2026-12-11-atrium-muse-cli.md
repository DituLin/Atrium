# Atrium local assistant CLI implementation plan

**Goal** Give Muse on the Mac mini a stable, permission-filtered CLI for device observations, device actions, feeding records and archive queries.

**Architecture** The CLI uses a dedicated integration credential and a loopback HTTPS Core origin. Core discovers currently granted objects and authorizes each call. Existing Core admin commands remain operator entry points. No external service is needed by the CLI itself. Spotify remains a separate integration.

- [x] Add CLI contracts and regression tests for `readings list/get`, `actions list/run/status`, `members list`, `feedings summary/list`, and `archives search/evidence`. Test through the actual command tree with a TLS Core endpoint. Accept a fixed service profile with a private token file. Emit bounded JSON with schema version and operation or observation metadata.
- [x] Implement scope-filtered device discovery and readout. Keep measurements, targets and room defaults explicit in config. A device can be discovered as soon as it is registered and granted. Use the existing IoT repository and its distinct timestamps.
- [x] Implement fixed typed device actions with a separate Home Assistant credential. Bind retries to a durable request receipt. Require operator approval by default and verify observed state before claiming success. Exercise dispatch, recording, replay, expiry, denial and ambiguous outcomes with an isolated provider.
- [x] Use canonical records for member feeding queries. Preserve coverage and measurement meaning. Reuse archive projections, but require separate member-scoped search and evidence permissions and verify subject before returning any evidence. Use synthetic cases for same-name records and cross-member requests.
- [x] Publish bilingual setup and Muse instructions. Test all commands with the built binary and an isolated Core. Verify read-only live Home Assistant mapping and grant revocation separately.
- [x] Test the installed Muse desktop account with synthetic prompts. It reported that its Mac operation surface skips Terminal. Core reported no additional authenticated request during the test.
- [ ] Verify a successful Muse call from a new mobile conversation once a supported execution path is available. Production rollout is a separate system service migration and requires an authorized cutover and appropriate grants.

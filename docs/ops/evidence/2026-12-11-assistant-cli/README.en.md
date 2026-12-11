# Local Atrium CLI acceptance

[中文](README.md) · [CLI guide and Muse instructions](../../assistant-cli.en.md)

On December 11, 2026, an isolated Core and the actual CLI binary ran on a Mac mini. The `--all-surfaces` fixture made 25 CLI calls covering reading updates, member discovery, feeding lists and daily totals, archive search and evidence, plus action requests, preview, approval and status. The simulated Home Assistant received zero control calls before approval and one after approval. Target readback matched and replay sent no further commands.

A separate Core fetched actual state using the existing Home Assistant read credential. All 13 readings were available, both bedroom defaults matched, and living-room air temperature and aquarium water temperature resolved separately. Queries returned Core request IDs. Revoking the isolated identity denied the next call. This instance used an independent database with controls disabled.

Signed-in Muse 15.1 received two prompts in a test side chat, one for CLI help and one for a synthetic water temperature. It reported that its Mac computer control skips Terminal. The fixture Core recorded six authenticated reads before and after the probe, all from the self-test. Desktop invocation did not succeed. Mobile conversations and lock-screen behavior are unverified. Production Core was not switched.

See the [CLI guide](../../assistant-cli.en.md) for the fixture, permissions and Muse instructions.

## Muse Custom Connector test

The isolated MCP adapter on the Mac mini provides one synthetic aquarium temperature tool. The loopback test returned `31.927 °C`. Request `req_231d8fa86f4d5eb4` matched an `integration.request` with `iot.read` and HTTP 200 in the isolated Core log.

A separate trial established a temporary HTTPS tunnel. Automated approval blocked the public authentication check before it sent the test credential. The instance recorded six authenticated reading requests both before and after the attempt, all from its self-test. The tunnel and synthetic Core were stopped and the adapter's temporary credentials were removed. Muse setup and a fresh phone side chat remain unverified. See the [synthetic verification fixture](../../../../scripts/fixtures/muse-readings/README.md) to reproduce.

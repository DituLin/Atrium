# Local Atrium CLI acceptance

[中文](README.md) · [CLI guide and Muse instructions](../../assistant-cli.en.md)

On December 11, 2026, an isolated Core and the actual CLI binary ran on a Mac mini. The `--all-surfaces` fixture made 25 CLI calls covering reading updates, member discovery, feeding lists and daily totals, archive search and evidence, plus action requests, preview, approval and status. The simulated Home Assistant received zero control calls before approval and one after approval. Target readback matched and replay sent no further commands.

A separate Core fetched actual state using the existing Home Assistant read credential. All 13 readings were available, both bedroom defaults matched, and living-room air temperature and aquarium water temperature resolved separately. Queries returned Core request IDs. Revoking the isolated identity denied the next call. This instance used an independent database with controls disabled.

Signed-in Muse 15.1 received two prompts in a test side chat, one for CLI help and one for a synthetic water temperature. It reported that its Mac computer control skips Terminal. The fixture Core recorded six authenticated reads before and after the probe, all from the self-test. Desktop invocation did not succeed. Mobile conversations and lock-screen behavior are unverified. Production Core was not switched.

See the [CLI guide](../../assistant-cli.en.md) for the fixture, permissions and Muse instructions.

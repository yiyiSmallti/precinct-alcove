# Alcove OpenUI

Desktop Go embeds `OpenUI/`. The iOS target copies the same directory into its app bundle. Both hosts pass the current message, streaming flag, theme and writability to the official OpenUI `Renderer` with `openuiChatLibrary`. Each card has its own temporary page. The host supplies a snapshot when remounting the card.

`runtime.gz` contains the unmodified JavaScript and CSS distribution from [@openuidev/browser-bundle 0.2.4](https://www.npmjs.com/package/@openuidev/browser-bundle/v/0.2.4), packed as a gzip-compressed JSON pair to fit WebView2's inline document limit. The upstream license is in `OpenUI/LICENSE`. No npm access is needed when building Alcove.

Run `sh internal/openui/update.sh` with Node and npm to reproduce the asset. Review the version and archive digest in the script before updating. Check the public API, the component signatures in `OpenUI/prompt.txt`, and the example in [the guide](../../docs/visualizations.md) against the new library.

Run `go test ./internal/openui ./internal/shell -run 'OpenUI|LocalRenderer|Visual'`. On a clean demo simulator, run `PairAndApproveUITests/testDemoOpenUI` with `TEST_RUNNER_ALCOVE_VISUALS_UI=1`. Exercise both streaming and completed messages after updating the bundle.

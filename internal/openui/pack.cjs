// Keep the HTML below WebView2's NavigateToString size limit.
const fs = require("node:fs")
const {gzipSync} = require("node:zlib")
const read = name => fs.readFileSync(process.argv[2] + "/" + name, "utf8")
const payload = JSON.stringify([read("openui-bundle.min.js"), read("openui-styles.css")])
fs.writeFileSync("OpenUI/runtime.gz", gzipSync(payload, {level: 9}))

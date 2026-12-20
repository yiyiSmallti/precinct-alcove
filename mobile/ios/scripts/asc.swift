// Talks to the App Store Connect API for .github/workflows/testflight.yml.
//
//   swift asc.swift next-build <bundle id>
//       prints one more than the highest build number uploaded for the app
//   swift asc.swift distribute <bundle id> <version> <build> <group,group…> <what to test file>
//       waits until Apple has processed the build, writes what to test (in
//       Simplified Chinese, the app's test information language), adds it
//       to the tester groups and, when one of them is external, submits it
//       to beta app review if it needs to be
//
// The API key comes from ASC_KEY_ID, ASC_ISSUER_ID and ASC_KEY_PATH (the
// .p8 file App Store Connect gave). Only Foundation and CryptoKit, so it
// runs with the Swift that comes with Xcode.
import CryptoKit
import Foundation

struct Failure: Error, CustomStringConvertible {
    let description: String
    init(_ s: String) { description = s }
}

let api = URL(string: "https://api.appstoreconnect.apple.com/v1/")!

func env(_ name: String) throws -> String {
    guard let v = ProcessInfo.processInfo.environment[name], !v.isEmpty else { throw Failure("\(name) is not set") }
    return v
}

func base64URL(_ d: Data) -> String {
    d.base64EncodedString().replacingOccurrences(of: "+", with: "-")
        .replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "=", with: "")
}

/// A token good for 20 minutes, the longest the API takes.
func token() throws -> String {
    let pem = try String(contentsOfFile: env("ASC_KEY_PATH"), encoding: .utf8)
    let key = try P256.Signing.PrivateKey(pemRepresentation: pem)
    let now = Int(Date().timeIntervalSince1970)
    let header = try JSONSerialization.data(withJSONObject: ["alg": "ES256", "kid": env("ASC_KEY_ID"), "typ": "JWT"])
    let claims = try JSONSerialization.data(withJSONObject: [
        "iss": env("ASC_ISSUER_ID"), "iat": now, "exp": now + 1200, "aud": "appstoreconnect-v1",
    ])
    let signed = base64URL(header) + "." + base64URL(claims)
    let sig = try key.signature(for: Data(signed.utf8))
    return signed + "." + base64URL(sig.rawRepresentation)
}

typealias JSON = [String: Any]

@discardableResult
func call(_ method: String, _ path: String, _ query: [String: String] = [:], body: JSON? = nil) async throws -> JSON {
    var c = URLComponents(url: api.appendingPathComponent(path), resolvingAgainstBaseURL: false)!
    if !query.isEmpty { c.queryItems = query.sorted { $0.key < $1.key }.map { URLQueryItem(name: $0.key, value: $0.value) } }
    var req = URLRequest(url: c.url!)
    req.httpMethod = method
    req.setValue("Bearer \(try token())", forHTTPHeaderField: "Authorization")
    if let body {
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try JSONSerialization.data(withJSONObject: body)
    }
    let (data, resp) = try await URLSession.shared.data(for: req)
    let status = (resp as? HTTPURLResponse)?.statusCode ?? 0
    guard (200..<300).contains(status) else {
        throw Failure("\(method) \(path): HTTP \(status): \(String(decoding: data, as: UTF8.self))")
    }
    if data.isEmpty { return [:] }
    return (try JSONSerialization.jsonObject(with: data)) as? JSON ?? [:]
}

func items(_ j: JSON) -> [JSON] { j["data"] as? [JSON] ?? [] }
func attrs(_ j: JSON) -> JSON { j["attributes"] as? JSON ?? [:] }

func appID(_ bundle: String) async throws -> String {
    let apps = items(try await call("GET", "apps", ["filter[bundleId]": bundle, "fields[apps]": "bundleId"]))
    guard let app = apps.first(where: { attrs($0)["bundleId"] as? String == bundle }), let id = app["id"] as? String else {
        throw Failure("App Store Connect has no app with bundle ID \(bundle)")
    }
    return id
}

func nextBuild(_ bundle: String) async throws {
    let app = try await appID(bundle)
    let builds = items(try await call("GET", "builds", [
        "filter[app]": app, "sort": "-uploadedDate", "limit": "200", "fields[builds]": "version",
    ]))
    let highest = builds.compactMap { Int(attrs($0)["version"] as? String ?? "") }.max() ?? 0
    print(highest + 1)
}

func distribute(_ bundle: String, _ version: String, _ build: String, _ groupNames: [String], _ notesFile: String) async throws {
    let notes = try String(contentsOfFile: notesFile, encoding: .utf8).trimmingCharacters(in: .whitespacesAndNewlines)
    guard !notes.isEmpty else { throw Failure("\(notesFile) is empty; testers must be told what to test") }
    let app = try await appID(bundle)

    // Apple processes an upload for a few minutes, now and then much longer;
    // a build appears in the API only some time after the upload.
    var buildID = ""
    let deadline = Date().addingTimeInterval(60 * 60)
    while true {
        let found = items(try await call("GET", "builds", [
            "filter[app]": app, "filter[version]": build, "filter[preReleaseVersion.version]": version,
            "fields[builds]": "processingState",
        ]))
        let state = found.first.map { attrs($0)["processingState"] as? String ?? "" } ?? "NOT_FOUND"
        print("build \(version) (\(build)): \(state)")
        if state == "VALID", let id = found.first?["id"] as? String { buildID = id; break }
        if state == "FAILED" || state == "INVALID" { throw Failure("Apple could not process build \(version) (\(build)): \(state)") }
        if Date() > deadline { throw Failure("build \(version) (\(build)) is still \(state) after an hour") }
        try await Task.sleep(nanoseconds: 30_000_000_000)
    }

    // What to test, which beta app review asks for with every build.
    let locales = items(try await call("GET", "builds/\(buildID)/betaBuildLocalizations"))
    if let zh = locales.first(where: { attrs($0)["locale"] as? String == "zh-Hans" }), let id = zh["id"] as? String {
        try await call("PATCH", "betaBuildLocalizations/\(id)", body: [
            "data": ["type": "betaBuildLocalizations", "id": id, "attributes": ["whatsNew": notes]],
        ])
    } else {
        try await call("POST", "betaBuildLocalizations", body: [
            "data": [
                "type": "betaBuildLocalizations",
                "attributes": ["locale": "zh-Hans", "whatsNew": notes],
                "relationships": ["build": ["data": ["type": "builds", "id": buildID]]],
            ],
        ])
    }

    // Internal groups get the build at once; external ones once beta app
    // review lets it through.
    var anyExternal = false
    var missed: [String] = []
    for groupName in groupNames {
        let groups = items(try await call("GET", "betaGroups", [
            "filter[app]": app, "filter[name]": groupName,
            "fields[betaGroups]": "name,isInternalGroup,hasAccessToAllBuilds,publicLinkEnabled,publicLink",
        ]))
        guard let group = groups.first(where: { attrs($0)["name"] as? String == groupName }), let groupID = group["id"] as? String else {
            throw Failure("AlcoveGO has no tester group named \(groupName)")
        }
        let internalGroup = attrs(group)["isInternalGroup"] as? Bool ?? false
        if internalGroup, attrs(group)["hasAccessToAllBuilds"] as? Bool == true {
            print("\(groupName) gets every build already")
            continue
        }
        // A build Apple just called VALID can be unknown to the group for a
        // while longer (404 NOT_FOUND on the build), usually 5 to 10 minutes
        // but sometimes more: try again for half an hour. The build is in
        // TestFlight by now either way, so running out of time only warns.
        let groupDeadline = Date().addingTimeInterval(30 * 60)
        var added = false
        while true {
            do {
                try await call("POST", "betaGroups/\(groupID)/relationships/builds", body: [
                    "data": [["type": "builds", "id": buildID]],
                ])
                added = true
                break
            } catch let f as Failure where f.description.contains("HTTP 404") {
                if Date() > groupDeadline { break }
                print("\(groupName) does not see the build yet, trying again")
                try await Task.sleep(nanoseconds: 30_000_000_000)
            }
        }
        if added {
            print("added to \(groupName)")
            if !internalGroup {
                anyExternal = true
                if groupName == "公测", attrs(group)["publicLinkEnabled"] as? Bool == true,
                   let link = attrs(group)["publicLink"] as? String, link.hasPrefix("https://testflight.apple.com/join/") {
                    print("AlcoveGO 公测：\(link)")
                }
            }
        } else {
            missed.append(groupName)
            print("::warning::Build \(build) is in TestFlight but \(groupName) still did not see it after 30 minutes: add it to \(groupName) by hand")
        }
    }
    guard anyExternal else { return }
    let groupName = groupNames.filter { !missed.contains($0) }.joined(separator: ", ")

    let detail = try await call("GET", "builds/\(buildID)/buildBetaDetail")
    let external = attrs(detail["data"] as? JSON ?? [:])["externalBuildState"] as? String ?? ""
    switch external {
    case "READY_FOR_BETA_SUBMISSION":
        do {
            try await call("POST", "betaAppReviewSubmissions", body: [
                "data": [
                    "type": "betaAppReviewSubmissions",
                    "relationships": ["build": ["data": ["type": "builds", "id": buildID]]],
                ],
            ])
            print("submitted to beta app review")
        } catch let f as Failure where f.description.contains("ANOTHER_BUILD_IN_REVIEW") {
            // Apple reviews one build of a version at a time. This one waits
            // in the group; the next merge submits its newer build, or submit
            // this one by hand once the review ends.
            print("::warning::Build \(build) is in \(groupName) but not submitted: another build of \(version) is still in beta app review")
        }
    case "MISSING_EXPORT_COMPLIANCE":
        throw Failure("build \(build) misses export compliance: set ITSAppUsesNonExemptEncryption in the app")
    default:
        print("external testing: \(external)")
    }
}

let args = Array(CommandLine.arguments.dropFirst())
do {
    switch args.first {
    case "next-build" where args.count == 2:
        try await nextBuild(args[1])
    case "distribute" where args.count == 6:
        try await distribute(args[1], args[2], args[3], args[4].split(separator: ",").map { $0.trimmingCharacters(in: .whitespaces) }, args[5])
    default:
        throw Failure("usage: asc.swift next-build <bundle id> | distribute <bundle id> <version> <build> <group,group…> <what to test file>")
    }
} catch {
    FileHandle.standardError.write(Data("asc: \(error)\n".utf8))
    exit(1)
}

import Foundation
import XCTest

enum FixtureLoader {
    static func decode<T: Decodable>(_ relativePath: String, as type: T.Type = T.self, file: StaticString = #filePath, line: UInt = #line) throws -> T {
        try JSONDecoder().decode(T.self, from: data(relativePath, file: file, line: line))
    }

    static func data(_ relativePath: String, file: StaticString = #filePath, line: UInt = #line) throws -> Data {
        #if SWIFT_PACKAGE
        let bundle = Bundle.module
        #else
        let bundle = Bundle(for: FixtureSentinel.self)
        #endif
        guard let rootURL = bundle.url(forResource: "fixtures", withExtension: nil) else {
            XCTFail("Missing fixtures resource bundle", file: file, line: line)
            throw NSError(domain: "FixtureLoader", code: 1)
        }
        let url = rootURL.appendingPathComponent(relativePath)
        return try Data(contentsOf: url)
    }

    static func jsonObject(_ relativePath: String, file: StaticString = #filePath, line: UInt = #line) throws -> Any {
        try JSONSerialization.jsonObject(with: data(relativePath, file: file, line: line))
    }

    static func jsonPaths(under relativeDirectory: String, file: StaticString = #filePath, line: UInt = #line) throws -> [String] {
        #if SWIFT_PACKAGE
        let bundle = Bundle.module
        #else
        let bundle = Bundle(for: FixtureSentinel.self)
        #endif
        guard let rootURL = bundle.url(forResource: "fixtures", withExtension: nil) else {
            XCTFail("Missing fixtures resource bundle", file: file, line: line)
            throw NSError(domain: "FixtureLoader", code: 1)
        }
        let directoryURL = rootURL.appendingPathComponent(relativeDirectory).resolvingSymlinksInPath()
        guard let enumerator = FileManager.default.enumerator(at: directoryURL, includingPropertiesForKeys: nil) else {
            XCTFail("Missing fixture directory \(relativeDirectory)", file: file, line: line)
            throw NSError(domain: "FixtureLoader", code: 2)
        }
        return enumerator.compactMap { item -> String? in
            guard let url = item as? URL, url.pathExtension == "json" else { return nil }
            let resolved = url.resolvingSymlinksInPath()
            return relativeDirectory + "/" + resolved.path.replacingOccurrences(of: directoryURL.path + "/", with: "")
        }.sorted()
    }
}

private final class FixtureSentinel {}

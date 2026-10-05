import CoreTransferable
import Darwin
import DerbyCore
import Foundation
import ImageIO
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers
import UIKit
import VisionKit

private func attachmentSourceLstat(_ url: URL) -> stat? {
    var info = stat()
    let result = url.path.withCString { Darwin.lstat($0, &info) }
    return result == 0 ? info : nil
}

public enum DerbyAttachmentSourceError: Error, Sendable {
    case sourceSelectionFailed
    case sourceUnavailable
    case sourceNotRegularFile
    case sourceSymbolicLink
    case outputMissing
    case outputNotRegularFile
    case outputSymbolicLink
    case outputZeroBytes
    case outputTooLarge
    case outputWriteFailed
    case unsupportedSourceType
    case featureUnavailable
    case encodeFailed
    case underlying
}

extension DerbyAttachmentSourceError: CustomStringConvertible {
    public var description: String {
        switch self {
        case .sourceSelectionFailed: return "Attachment selection failed."
        case .sourceUnavailable: return "The selected attachment is unavailable."
        case .sourceNotRegularFile, .sourceSymbolicLink: return "The selected attachment is not a safe regular file."
        case .outputMissing, .outputNotRegularFile, .outputSymbolicLink, .outputWriteFailed: return "Derby could not create a private attachment file."
        case .outputZeroBytes: return "The selected attachment is empty."
        case .outputTooLarge: return "The selected attachment exceeds 25 MiB."
        case .unsupportedSourceType: return "That attachment type is unsupported."
        case .featureUnavailable: return "That attachment source is unavailable on this device."
        case .encodeFailed: return "Derby could not encode the attachment."
        case .underlying: return "Attachment preparation failed."
        }
    }
}

public struct DerbyFileBackedAttachmentSource: Sendable {
    public let isFileBacked: Bool
    public let source: DerbyAttachmentSource

    public init(source: DerbyAttachmentSource, isFileBacked: Bool = true) {
        self.isFileBacked = isFileBacked
        self.source = source
    }

    public var sourceFileURL: URL {
        source.sourceFileURL
    }

    public var filename: String {
        source.filename
    }

    public var mediaType: String {
        source.mediaType
    }

    public var byteCount: Int64 {
        source.byteCount
    }
}

public typealias DerbyAttachmentSourceHandler = @MainActor @Sendable (Result<DerbyFileBackedAttachmentSource, DerbyAttachmentSourceError>) -> Void

public enum DerbyAttachmentSourcePresets {
    public static let maxUploadBytes = DerbyAttachmentTransferConstants.maxUploadBytes
    public static let fileImporterContentTypes: [UTType] = [
        .item,
        .image,
        .audio,
        .movie,
        .pdf,
        .text
    ]

    public static let photosPickerContentFilter: PHPickerFilter = .any(of: [.images, .videos])
}

private struct DerbyPhotoTransferFile: Transferable {
    let url: URL

    static var transferRepresentation: some TransferRepresentation {
        FileRepresentation(importedContentType: .image) { received in
            try importReceivedFile(received.file)
        }
        FileRepresentation(importedContentType: .movie) { received in
            try importReceivedFile(received.file)
        }
    }

    private static func importReceivedFile(_ sourceURL: URL) throws -> DerbyPhotoTransferFile {
        let directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("DerbyPhotoTransferImports", isDirectory: true)
        let destination = directory.appendingPathComponent(UUID().uuidString.lowercased(), isDirectory: false)
        _ = try copyChunked(from: sourceURL, to: destination)
        return DerbyPhotoTransferFile(url: destination)
    }
}

public struct DerbyFileImporterModifier: ViewModifier {
    @Binding private var isPresented: Bool
    private let destinationURL: () -> URL
    private let onResult: DerbyAttachmentSourceHandler
    private let contentTypes: [UTType]

    public init(
        isPresented: Binding<Bool>,
        destinationURL: @escaping () -> URL,
        contentTypes: [UTType] = DerbyAttachmentSourcePresets.fileImporterContentTypes,
        onResult: @escaping DerbyAttachmentSourceHandler
    ) {
        _isPresented = isPresented
        self.destinationURL = destinationURL
        self.contentTypes = contentTypes
        self.onResult = onResult
    }

    public func body(content: Content) -> some View {
        content
            .fileImporter(
                isPresented: $isPresented,
                allowedContentTypes: contentTypes,
                allowsMultipleSelection: false
            ) { result in
                Task {
                    switch result {
                    case .success(let urls):
                        guard let url = urls.first else {
                            onResult(.failure(.sourceUnavailable))
                            return
                        }
                        let destination = destinationURL()
                        Task {
                            onResult(await prepareDocumentImportSourceOffMain(from: url, destinationURL: destination))
                        }
                    case .failure:
                        onResult(.failure(.sourceSelectionFailed))
                    }
                }
            }
    }
}

public struct DerbyPhotosPickerModifier: ViewModifier {
    @Binding private var selection: PhotosPickerItem?
    private let destinationURL: () -> URL
    private let onResult: DerbyAttachmentSourceHandler
    private let matching: PHPickerFilter

    public init(
        selection: Binding<PhotosPickerItem?>,
        destinationURL: @escaping () -> URL,
        matching: PHPickerFilter = DerbyAttachmentSourcePresets.photosPickerContentFilter,
        onResult: @escaping DerbyAttachmentSourceHandler
    ) {
        _selection = selection
        self.destinationURL = destinationURL
        self.matching = matching
        self.onResult = onResult
    }

    public func body(content: Content) -> some View {
        PhotosPicker(selection: $selection, matching: matching) {
            content
        }
        .onChange(of: selection) { _, newValue in
            guard let item = newValue else { return }
            let destination = destinationURL()
            Task {
                onResult(await preparePhotosPickerSourceOffMain(from: item, destinationURL: destination))
            }
            selection = nil
        }
    }
}

public struct DerbyProgrammaticPhotosPickerModifier: ViewModifier {
    @Binding private var isPresented: Bool
    @Binding private var selection: PhotosPickerItem?
    private let destinationURL: () -> URL
    private let matching: PHPickerFilter
    private let onResult: DerbyAttachmentSourceHandler

    public init(
        isPresented: Binding<Bool>,
        selection: Binding<PhotosPickerItem?>,
        destinationURL: @escaping () -> URL,
        matching: PHPickerFilter = DerbyAttachmentSourcePresets.photosPickerContentFilter,
        onResult: @escaping DerbyAttachmentSourceHandler
    ) {
        _isPresented = isPresented
        _selection = selection
        self.destinationURL = destinationURL
        self.matching = matching
        self.onResult = onResult
    }

    public func body(content: Content) -> some View {
        content
            .photosPicker(isPresented: $isPresented, selection: $selection, matching: matching)
            .onChange(of: selection) { _, newValue in
                guard let item = newValue else { return }
                let destination = destinationURL()
                Task {
                    onResult(await preparePhotosPickerSourceOffMain(from: item, destinationURL: destination))
                }
                selection = nil
            }
    }
}

extension View {
    public func derbyProgrammaticPhotosPickerSource(
        isPresented: Binding<Bool>,
        selection: Binding<PhotosPickerItem?>,
        destinationURL: @escaping () -> URL,
        matching: PHPickerFilter = DerbyAttachmentSourcePresets.photosPickerContentFilter,
        onResult: @escaping DerbyAttachmentSourceHandler
    ) -> some View {
        modifier(
            DerbyProgrammaticPhotosPickerModifier(
                isPresented: isPresented,
                selection: selection,
                destinationURL: destinationURL,
                matching: matching,
                onResult: onResult
            )
        )
    }
}

private struct DerbyCameraCapture: @unchecked Sendable {
    let image: UIImage
}

public struct DerbyCameraPickerRepresentable: UIViewControllerRepresentable {
    @Binding private var isPresented: Bool
    private let destinationURL: () -> URL
    private let onResult: DerbyAttachmentSourceHandler
    private let onCancel: (() -> Void)?
    private let showsCameraControls: Bool

    public init(
        isPresented: Binding<Bool>,
        destinationURL: @escaping () -> URL,
        showsCameraControls: Bool = true,
        onResult: @escaping DerbyAttachmentSourceHandler,
        onCancel: (() -> Void)? = nil
    ) {
        _isPresented = isPresented
        self.destinationURL = destinationURL
        self.showsCameraControls = showsCameraControls
        self.onResult = onResult
        self.onCancel = onCancel
    }

    /// Camera capture is unavailable on simulators without camera hardware; check this before presenting.
    public static var isSupported: Bool {
        UIImagePickerController.isSourceTypeAvailable(.camera)
    }

    public func makeUIViewController(context: Context) -> UIImagePickerController {
        let picker = UIImagePickerController()
        picker.sourceType = .camera
        picker.allowsEditing = false
        picker.showsCameraControls = showsCameraControls
        picker.delegate = context.coordinator

        picker.mediaTypes = [UTType.image.identifier]
        picker.cameraCaptureMode = .photo
        return picker
    }

    public func updateUIViewController(_ uiViewController: UIImagePickerController, context: Context) {
        guard Self.isSupported else {
            Task { @MainActor in
                isPresented = false
                onCancel?()
                onResult(.failure(.featureUnavailable))
            }
            return
        }
        if !isPresented {
            uiViewController.dismiss(animated: true)
        }
    }

    public func makeCoordinator() -> Coordinator {
        Coordinator(self)
    }

    public final class Coordinator: NSObject, UINavigationControllerDelegate, UIImagePickerControllerDelegate {
        private let parent: DerbyCameraPickerRepresentable

        init(_ parent: DerbyCameraPickerRepresentable) {
            self.parent = parent
        }

        public func imagePickerControllerDidCancel(_ picker: UIImagePickerController) {
            parent.isPresented = false
            parent.onCancel?()
        }

        public func imagePickerController(
            _ picker: UIImagePickerController,
            didFinishPickingMediaWithInfo info: [UIImagePickerController.InfoKey: Any]
        ) {
            parent.isPresented = false
            let outputURL = parent.destinationURL()
            let capture = (info[.originalImage] as? UIImage).map { DerbyCameraCapture(image: $0) }

            Task {
                guard let capture else {
                    parent.onResult(.failure(.unsupportedSourceType))
                    return
                }
                parent.onResult(await prepareCameraCaptureOffMain(capture, destinationURL: outputURL))
            }
        }
    }
}

public struct DerbyDocumentScannerRepresentable: UIViewControllerRepresentable {
    @Binding private var isPresented: Bool
    private let destinationURL: () -> URL
    private let onResult: DerbyAttachmentSourceHandler
    private let onCancel: (() -> Void)?

    public init(
        isPresented: Binding<Bool>,
        destinationURL: @escaping () -> URL,
        onResult: @escaping DerbyAttachmentSourceHandler,
        onCancel: (() -> Void)? = nil
    ) {
        _isPresented = isPresented
        self.destinationURL = destinationURL
        self.onResult = onResult
        self.onCancel = onCancel
    }

    /// VNDocumentCamera is commonly unsupported on Simulator. Gate presentation with
    /// `VNDocumentCameraViewController.isSupported` before presenting this representable.
    public static var isSupported: Bool {
        VNDocumentCameraViewController.isSupported
    }

    public func makeUIViewController(context: Context) -> VNDocumentCameraViewController {
        let scanner = VNDocumentCameraViewController()
        scanner.delegate = context.coordinator
        return scanner
    }

    public func updateUIViewController(_ uiViewController: VNDocumentCameraViewController, context: Context) {
        guard Self.isSupported else {
            Task { @MainActor in
                isPresented = false
                onCancel?()
                onResult(.failure(.featureUnavailable))
            }
            return
        }
        if !isPresented {
            uiViewController.dismiss(animated: true)
        }
    }

    public func makeCoordinator() -> Coordinator {
        Coordinator(self)
    }

    public final class Coordinator: NSObject, VNDocumentCameraViewControllerDelegate {
        private let parent: DerbyDocumentScannerRepresentable

        init(_ parent: DerbyDocumentScannerRepresentable) {
            self.parent = parent
        }

        public func documentCameraViewControllerDidCancel(_ controller: VNDocumentCameraViewController) {
            parent.isPresented = false
            parent.onCancel?()
        }

        public func documentCameraViewController(
            _ controller: VNDocumentCameraViewController,
            didFinishWith scan: VNDocumentCameraScan
        ) {
            parent.isPresented = false
            let outputURL = parent.destinationURL()

            Task {
                do {
                    let bytes = try renderScanToPDF(scan: scan, destinationURL: outputURL)
                    let prepared = try makePayload(
                        at: outputURL,
                        kind: .scanner,
                        sourceType: .pdf,
                        filenameHint: outputURL.lastPathComponent,
                        byteCount: bytes
                    )
                    await parent.onResult(.success(prepared))
                } catch {
                    try? FileManager.default.removeItem(at: outputURL)
                    await parent.onResult(.failure(mapError(error)))
                }
            }
        }

        public func documentCameraViewController(
            _ controller: VNDocumentCameraViewController,
            didFailWithError error: Error
        ) {
            parent.isPresented = false
            Task {
                await parent.onResult(.failure(mapError(error)))
            }
        }
    }
}

public extension View {
    func derbyFileImporterSource(
        isPresented: Binding<Bool>,
        destinationURL: @escaping () -> URL,
        contentTypes: [UTType] = DerbyAttachmentSourcePresets.fileImporterContentTypes,
        onResult: @escaping DerbyAttachmentSourceHandler
    ) -> some View {
        modifier(
            DerbyFileImporterModifier(
                isPresented: isPresented,
                destinationURL: destinationURL,
                contentTypes: contentTypes,
                onResult: onResult
            )
        )
    }

    func derbyPhotosPickerSource(
        selection: Binding<PhotosPickerItem?>,
        destinationURL: @escaping () -> URL,
        matching: PHPickerFilter = DerbyAttachmentSourcePresets.photosPickerContentFilter,
        onResult: @escaping DerbyAttachmentSourceHandler
    ) -> some View {
        modifier(
            DerbyPhotosPickerModifier(
                selection: selection,
                destinationURL: destinationURL,
                matching: matching,
                onResult: onResult
            )
        )
    }
}

private func prepareDocumentImportSourceOffMain(from sourceURL: URL, destinationURL: URL) async -> Result<DerbyFileBackedAttachmentSource, DerbyAttachmentSourceError> {
    await Task.detached(priority: .userInitiated) {
        do {
            return .success(try prepareDocumentImportSource(from: sourceURL, destinationURL: destinationURL))
        } catch {
            return .failure(mapError(error))
        }
    }.value
}

private func prepareDocumentImportSource(from sourceURL: URL, destinationURL: URL) throws -> DerbyFileBackedAttachmentSource {
    try withSecurityScopedAccess(sourceURL) {
        let values = try sourceURL.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey, .contentTypeKey])
        guard values.isRegularFile == true else { throw DerbyAttachmentSourceError.sourceNotRegularFile }
        if values.isSymbolicLink == true { throw DerbyAttachmentSourceError.sourceSymbolicLink }

        let copied = try copyChunked(from: sourceURL, to: destinationURL)
        return try makePayload(
            at: destinationURL,
            kind: .document,
            sourceType: values.contentType,
            filenameHint: sourceURL.lastPathComponent,
            byteCount: copied
        )
    }
}

private func preparePhotosPickerSourceOffMain(from item: PhotosPickerItem, destinationURL: URL) async -> Result<DerbyFileBackedAttachmentSource, DerbyAttachmentSourceError> {
    await Task.detached(priority: .userInitiated) {
        do {
            return .success(try await preparePhotosPickerSource(from: item, destinationURL: destinationURL))
        } catch {
            return .failure(mapError(error))
        }
    }.value
}

private func preparePhotosPickerSource(from item: PhotosPickerItem, destinationURL: URL) async throws -> DerbyFileBackedAttachmentSource {
    let contentType = item.supportedContentTypes.first { type in
        type.conforms(to: .image) || type.conforms(to: .movie)
    } ?? item.supportedContentTypes.first ?? .data

    guard let transfer = try await item.loadTransferable(type: DerbyPhotoTransferFile.self) else {
        throw DerbyAttachmentSourceError.sourceUnavailable
    }
    defer { try? FileManager.default.removeItem(at: transfer.url) }
    let copied = try copyChunked(from: transfer.url, to: destinationURL)
    let extensionName = contentType.preferredFilenameExtension ?? "bin"
    let filename = (item.itemIdentifier ?? "photo") + "." + extensionName
    return try makePayload(
        at: destinationURL,
        kind: .photo,
        sourceType: contentType,
        filenameHint: filename,
        byteCount: copied
    )
}

private func prepareCameraCaptureOffMain(_ capture: DerbyCameraCapture, destinationURL: URL) async -> Result<DerbyFileBackedAttachmentSource, DerbyAttachmentSourceError> {
    await Task.detached(priority: .userInitiated) {
        do {
            let bytes = try writeImageCapture(image: capture.image, to: destinationURL)
            return .success(try makePayload(
                at: destinationURL,
                kind: .camera,
                sourceType: inferPhotoType(for: destinationURL),
                filenameHint: destinationURL.lastPathComponent,
                byteCount: bytes
            ))
        } catch {
            try? FileManager.default.removeItem(at: destinationURL)
            return .failure(mapError(error))
        }
    }.value
}

private func writeImageCapture(image: UIImage, to destinationURL: URL) throws -> Int64 {
    let fileType = inferPhotoType(for: destinationURL)

    let preparedDestination = destinationURL
    let fileManager = FileManager.default
    try prepareDestination(preparedDestination, createFile: false)

    guard let cgImage = image.cgImage else { throw DerbyAttachmentSourceError.encodeFailed }

    guard let destination = CGImageDestinationCreateWithURL(preparedDestination as CFURL, fileType.identifier as CFString, 1, nil) else {
        throw DerbyAttachmentSourceError.encodeFailed
    }

    let properties: [CFString: Any] = [
        kCGImagePropertyOrientation: cgImageOrientation(for: image.imageOrientation) as NSNumber
    ]
    CGImageDestinationAddImage(destination, cgImage, properties as CFDictionary)

    guard CGImageDestinationFinalize(destination) else {
        try? fileManager.removeItem(at: preparedDestination)
        throw DerbyAttachmentSourceError.encodeFailed
    }
    try fileManager.setAttributes([.posixPermissions: 0o600], ofItemAtPath: preparedDestination.path)

    return try validateOutputFile(url: preparedDestination)
}

private func renderScanToPDF(scan: VNDocumentCameraScan, destinationURL: URL) throws -> Int64 {
    guard scan.pageCount > 0 else { throw DerbyAttachmentSourceError.unsupportedSourceType }

    try prepareDestination(destinationURL, createFile: false)

    guard let destination = CGImageDestinationCreateWithURL(
        destinationURL as CFURL,
        UTType.pdf.identifier as CFString,
        scan.pageCount,
        nil
    ) else {
        throw DerbyAttachmentSourceError.encodeFailed
    }

    var renderedPages = 0
    for index in 0..<scan.pageCount {
        autoreleasepool {
            let pageImage = scan.imageOfPage(at: index)
            if let cgImage = pageImage.cgImage {
                CGImageDestinationAddImage(destination, cgImage, nil)
                renderedPages += 1
            }
        }
    }

    guard renderedPages > 0 else { throw DerbyAttachmentSourceError.unsupportedSourceType }

    guard CGImageDestinationFinalize(destination) else {
        throw DerbyAttachmentSourceError.encodeFailed
    }
    try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: destinationURL.path)

    return try validateOutputFile(url: destinationURL)
}

private func makePayload(
    at url: URL,
    kind: DerbyAttachmentSourceKind,
    sourceType: UTType?,
    filenameHint: String,
    byteCount: Int64
) throws -> DerbyFileBackedAttachmentSource {
    guard byteCount > 0 else { throw DerbyAttachmentSourceError.outputZeroBytes }
    guard byteCount <= DerbyAttachmentSourcePresets.maxUploadBytes else { throw DerbyAttachmentSourceError.outputTooLarge }

    let validated = try validateOutputFile(url: url)
    guard validated == byteCount else {
        throw DerbyAttachmentSourceError.outputWriteFailed
    }

    let normalizedName = normalizeFilename(filenameHint)
    let normalizedType = normalizeMimeType(sourceType: sourceType, fallbackURL: url)

    return DerbyFileBackedAttachmentSource(
        source: DerbyAttachmentSource(
            kind: kind,
            sourceFileURL: url,
            filename: normalizedName,
            mediaType: normalizedType,
            byteCount: validated
        )
    )
}

private func withSecurityScopedAccess<T>(_ url: URL, _ body: () throws -> T) throws -> T {
    let started = url.startAccessingSecurityScopedResource()
    defer {
        if started {
            url.stopAccessingSecurityScopedResource()
        }
    }
    return try body()
}

private func prepareDestination(_ url: URL, createFile: Bool) throws {
    let manager = FileManager.default
    let destinationDirectory = url.deletingLastPathComponent()
    if !destinationDirectory.path.isEmpty {
        try manager.createDirectory(at: destinationDirectory, withIntermediateDirectories: true)
        guard let initial = attachmentSourceLstat(destinationDirectory),
              initial.st_mode & S_IFMT == S_IFDIR,
              initial.st_uid == getuid() else {
            throw DerbyAttachmentSourceError.outputWriteFailed
        }
        try manager.setAttributes([.posixPermissions: 0o700], ofItemAtPath: destinationDirectory.path)
        guard let secured = attachmentSourceLstat(destinationDirectory),
              secured.st_mode & S_IFMT == S_IFDIR,
              secured.st_uid == getuid(), secured.st_mode & 0o777 == 0o700 else {
            throw DerbyAttachmentSourceError.outputWriteFailed
        }
    }

    if let existing = attachmentSourceLstat(url) {
        if existing.st_mode & S_IFMT == S_IFLNK { throw DerbyAttachmentSourceError.outputSymbolicLink }
        if existing.st_mode & S_IFMT != S_IFREG { throw DerbyAttachmentSourceError.outputNotRegularFile }
        try manager.removeItem(at: url)
    }

    guard createFile else { return }
    guard manager.createFile(atPath: url.path, contents: nil, attributes: [.posixPermissions: 0o600]) else {
        throw DerbyAttachmentSourceError.outputWriteFailed
    }
}

private func copyChunked(from sourceURL: URL, to destinationURL: URL) throws -> Int64 {
    try prepareDestination(destinationURL, createFile: true)
    let sourceHandle = try FileHandle(forReadingFrom: sourceURL)
    let destinationHandle = try FileHandle(forWritingTo: destinationURL)

    defer {
        try? sourceHandle.close()
        try? destinationHandle.close()
    }

    do {
        var total: Int64 = 0
        while true {
            let chunk = try sourceHandle.read(upToCount: 32 * 1024)
            guard let chunk, !chunk.isEmpty else { break }
            total += Int64(chunk.count)
            if total > DerbyAttachmentSourcePresets.maxUploadBytes {
                throw DerbyAttachmentSourceError.outputTooLarge
            }
            try destinationHandle.write(contentsOf: chunk)
        }
        if total == 0 {
            throw DerbyAttachmentSourceError.outputZeroBytes
        }

        let finalSize = try validateOutputFile(url: destinationURL)
        guard finalSize == total else { throw DerbyAttachmentSourceError.outputWriteFailed }
        return finalSize
    } catch {
        try? FileManager.default.removeItem(at: destinationURL)
        throw mapError(error)
    }
}

private func validateOutputFile(url: URL) throws -> Int64 {
    guard let info = attachmentSourceLstat(url) else { throw DerbyAttachmentSourceError.outputMissing }
    if info.st_mode & S_IFMT == S_IFLNK { throw DerbyAttachmentSourceError.outputSymbolicLink }
    guard info.st_mode & S_IFMT == S_IFREG else { throw DerbyAttachmentSourceError.outputNotRegularFile }
    guard info.st_uid == getuid(), info.st_mode & 0o777 == 0o600 else {
        throw DerbyAttachmentSourceError.outputWriteFailed
    }

    let size = Int64(info.st_size)
    if size == 0 { throw DerbyAttachmentSourceError.outputZeroBytes }
    if size > DerbyAttachmentSourcePresets.maxUploadBytes { throw DerbyAttachmentSourceError.outputTooLarge }
    return size
}

private func inferPhotoType(for destinationURL: URL) -> UTType {
    switch destinationURL.pathExtension.lowercased() {
    case "png":
        return .png
    case "heic":
        return .heic
    case "heif":
        return .heif
    default:
        return .jpeg
    }
}

private func normalizeFilename(_ value: String) -> String {
    let sanitized = sanitize(value)
    if sanitized.isEmpty { return "attachment" }
    return sanitized
}

private func normalizeMimeType(sourceType: UTType?, fallbackURL: URL) -> String {
    if let preferred = sourceType?.preferredMIMEType {
        return normalizeMime(preferred)
    }

    return normalizeMime(fallbackMIME(for: fallbackURL.pathExtension.lowercased()))
}

private func fallbackMIME(for extensionLowercased: String) -> String {
    switch extensionLowercased {
    case "pdf":
        "application/pdf"
    case "jpg", "jpeg", "jfif":
        "image/jpeg"
    case "png":
        "image/png"
    case "heic", "heif":
        "image/heic"
    case "mov":
        "video/quicktime"
    case "mp4", "m4v":
        "video/mp4"
    case "m4a", "mp3":
        "audio/mp4"
    case "wav":
        "audio/wav"
    default:
        "application/octet-stream"
    }
}

private func normalizeMime(_ value: String) -> String {
    let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    let allowed = CharacterSet(charactersIn: "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!#$&^_.+-/")
    let normalizedScalars = trimmed.unicodeScalars.compactMap { scalar -> Character? in
        allowed.contains(scalar) ? Character(scalar) : nil
    }
    let normalized = String(normalizedScalars)
    if normalized.isEmpty { return "application/octet-stream" }
    return normalized
}

private func sanitize(_ value: String) -> String {
    let fileName = URL(fileURLWithPath: value).lastPathComponent
    let name = fileName.isEmpty ? "attachment" : fileName
    let split = name.split(separator: ".")

    if split.count == 1 {
        return sanitizePart(String(split[0]), allowedCharacters: CharacterSet.alphanumerics.union(CharacterSet(charactersIn: "._-")), fallback: "attachment")
    }

    let ext = String(split.last ?? "")
    let base = split.dropLast().joined(separator: ".")

    let safeBase = sanitizePart(base, allowedCharacters: CharacterSet.alphanumerics.union(CharacterSet(charactersIn: " _-")), fallback: "attachment")
    let safeExt = sanitizePart(ext, allowedCharacters: CharacterSet.alphanumerics, fallback: "")

    if safeExt.isEmpty {
        return safeBase
    }

    return "\(safeBase).\(safeExt)"
}

private func sanitizePart(_ value: String, allowedCharacters: CharacterSet, fallback: String) -> String {
    let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
    let filtered = trimmed.unicodeScalars.compactMap { scalar in
        allowedCharacters.contains(scalar) ? Character(scalar) : "_"
    }

    let sanitized = String(filtered).trimmingCharacters(in: .whitespacesAndNewlines)
        .prefix(180)

    if sanitized.isEmpty { return fallback }
    return String(sanitized)
}

private func cgImageOrientation(for orientation: UIImage.Orientation) -> Int {
    switch orientation {
    case .up:
        return 1
    case .upMirrored:
        return 2
    case .down:
        return 3
    case .downMirrored:
        return 4
    case .left:
        return 5
    case .leftMirrored:
        return 6
    case .right:
        return 7
    case .rightMirrored:
        return 8
    @unknown default:
        return 1
    }
}

private func mapError(_ error: Error) -> DerbyAttachmentSourceError {
    if let mapped = error as? DerbyAttachmentSourceError { return mapped }

    return .underlying
}

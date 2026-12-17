import Darwin
import ImageIO
import UIKit
import UniformTypeIdentifiers
import VisionKit

private let derbyMaxUploadBytes: Int64 = 25 * 1024 * 1024

private func attachmentLstat(_ url: URL) -> stat? {
    var info = stat()
    let result = url.path.withCString { Darwin.lstat($0, &info) }
    return result == 0 ? info : nil
}

private func derbyMakePrivateDirectory(_ url: URL) throws {
    let manager = FileManager.default
    try manager.createDirectory(at: url, withIntermediateDirectories: true)
    guard let initial = attachmentLstat(url),
          initial.st_mode & S_IFMT == S_IFDIR,
          initial.st_uid == getuid() else {
        throw DerbyCaptureError.writeFailed
    }
    try manager.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
    guard let secured = attachmentLstat(url),
          secured.st_mode & S_IFMT == S_IFDIR,
          secured.st_uid == getuid(),
          secured.st_mode & 0o777 == 0o700 else {
        throw DerbyCaptureError.writeFailed
    }
}

private func derbyPrepareDestination(_ url: URL) throws {
    try derbyMakePrivateDirectory(url.deletingLastPathComponent())
    let manager = FileManager.default
    if let existing = attachmentLstat(url) {
        if existing.st_mode & S_IFMT == S_IFLNK { throw DerbyCaptureError.symlink }
        if existing.st_mode & S_IFMT != S_IFREG { throw DerbyCaptureError.notRegular }
        try manager.removeItem(at: url)
    }
}

private func derbyValidateOutput(_ url: URL) throws -> Int64 {
    guard let info = attachmentLstat(url) else { throw DerbyCaptureError.missing }
    if info.st_mode & S_IFMT == S_IFLNK { throw DerbyCaptureError.symlink }
    guard info.st_mode & S_IFMT == S_IFREG else { throw DerbyCaptureError.notRegular }
    guard info.st_uid == getuid(), info.st_mode & 0o777 == 0o600 else {
        throw DerbyCaptureError.writeFailed
    }
    let size = Int64(info.st_size)
    if size <= 0 { throw DerbyCaptureError.empty }
    if size > derbyMaxUploadBytes { throw DerbyCaptureError.tooLarge }
    return size
}

private enum DerbyCaptureError: Error {
    case missing
    case empty
    case tooLarge
    case symlink
    case notRegular
    case writeFailed
    case encodeFailed
}

private func cgOrientation(_ orientation: UIImage.Orientation) -> Int {
    switch orientation {
    case .up: return 1
    case .upMirrored: return 2
    case .down: return 3
    case .downMirrored: return 4
    case .left: return 5
    case .leftMirrored: return 6
    case .right: return 7
    case .rightMirrored: return 8
    @unknown default: return 1
    }
}

private func writeJPEG(_ image: UIImage, to destinationURL: URL) throws -> Int64 {
    try derbyPrepareDestination(destinationURL)
    guard let cgImage = image.cgImage else { throw DerbyCaptureError.encodeFailed }
    guard let destination = CGImageDestinationCreateWithURL(
        destinationURL as CFURL,
        UTType.jpeg.identifier as CFString,
        1,
        nil
    ) else {
        throw DerbyCaptureError.encodeFailed
    }
    let properties: [CFString: Any] = [
        kCGImagePropertyOrientation: cgOrientation(image.imageOrientation) as NSNumber,
        kCGImageDestinationLossyCompressionQuality: 0.9 as NSNumber,
    ]
    CGImageDestinationAddImage(destination, cgImage, properties as CFDictionary)
    guard CGImageDestinationFinalize(destination) else {
        try? FileManager.default.removeItem(at: destinationURL)
        throw DerbyCaptureError.encodeFailed
    }
    try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: destinationURL.path)
    return try derbyValidateOutput(destinationURL)
}

private struct DerbyCapturedImage: @unchecked Sendable {
    let image: UIImage
}

private func finishCapture(
    requestId: UInt64,
    status: Int32,
    url: URL? = nil,
    filename: String? = nil,
    mediaType: String? = nil,
    size: Int64 = 0
) {
    guard status == 0, let url, let filename, let mediaType, size > 0 else {
        derby_ios_attachment_source_finish(requestId, status == 0 ? 2 : status, nil, nil, nil, 0)
        return
    }
    url.path.withCString { path in
        filename.withCString { name in
            mediaType.withCString { mime in
                derby_ios_attachment_source_finish(
                    requestId,
                    0,
                    path,
                    name,
                    mime,
                    UInt64(size)
                )
            }
        }
    }
}

@MainActor
final class DerbyAttachmentCapture: NSObject {
    static let shared = DerbyAttachmentCapture()

    private var cameraDelegate: DerbyCameraCaptureDelegate?
    private var scannerDelegate: DerbyScannerCaptureDelegate?

    private override init() {
        super.init()
    }

    func available(_ kind: UInt32) -> Bool {
        switch kind {
        case 2:
            return UIImagePickerController.isSourceTypeAvailable(.camera)
        case 3:
            return VNDocumentCameraViewController.isSupported
        default:
            return false
        }
    }

    func present(requestId: UInt64, kind: UInt32) -> Bool {
        guard let presenter = Self.topViewController(),
              let destination = Self.outputURL() else {
            return false
        }
        switch kind {
        case 2:
            guard UIImagePickerController.isSourceTypeAvailable(.camera) else { return false }
            let picker = UIImagePickerController()
            picker.sourceType = .camera
            picker.allowsEditing = false
            picker.mediaTypes = [UTType.image.identifier]
            picker.cameraCaptureMode = .photo
            let delegate = DerbyCameraCaptureDelegate(requestId: requestId, destination: destination) {
                [weak self] in self?.cameraDelegate = nil
            }
            picker.delegate = delegate
            cameraDelegate = delegate
            presenter.present(picker, animated: true)
            return true
        case 3:
            guard VNDocumentCameraViewController.isSupported else { return false }
            let scanner = VNDocumentCameraViewController()
            let delegate = DerbyScannerCaptureDelegate(requestId: requestId, destination: destination) {
                [weak self] in self?.scannerDelegate = nil
            }
            scanner.delegate = delegate
            scannerDelegate = delegate
            presenter.present(scanner, animated: true)
            return true
        default:
            return false
        }
    }

    private static func outputURL() -> URL? {
        let manager = FileManager.default
        guard let support = try? manager.url(
            for: .applicationSupportDirectory,
            in: .userDomainMask,
            appropriateFor: nil,
            create: true
        ) else {
            return nil
        }
        let directory = support.appendingPathComponent("Derby/attachment-sources", isDirectory: true)
        do {
            try derbyMakePrivateDirectory(directory)
        } catch {
            return nil
        }
        return directory
            .appendingPathComponent(UUID().uuidString.lowercased())
            .appendingPathExtension("jpg")
    }

    private static func topViewController() -> UIViewController? {
        let window = UIApplication.shared.connectedScenes
            .compactMap { $0 as? UIWindowScene }
            .flatMap(\.windows)
            .first(where: \.isKeyWindow)
            ?? UIApplication.shared.connectedScenes
                .compactMap { $0 as? UIWindowScene }
                .flatMap(\.windows)
                .first
        var top = window?.rootViewController
        while let presented = top?.presentedViewController {
            top = presented
        }
        return top
    }
}

private final class DerbyCameraCaptureDelegate: NSObject, UIImagePickerControllerDelegate, UINavigationControllerDelegate {
    private let requestId: UInt64
    private let destination: URL
    private let finished: () -> Void

    init(requestId: UInt64, destination: URL, finished: @escaping () -> Void) {
        self.requestId = requestId
        self.destination = destination
        self.finished = finished
    }

    func imagePickerControllerDidCancel(_ picker: UIImagePickerController) {
        picker.dismiss(animated: true)
        finishCapture(requestId: requestId, status: 1)
        finished()
    }

    func imagePickerController(
        _ picker: UIImagePickerController,
        didFinishPickingMediaWithInfo info: [UIImagePickerController.InfoKey: Any]
    ) {
        picker.dismiss(animated: true)
        guard let image = info[.originalImage] as? UIImage else {
            finishCapture(requestId: requestId, status: 2)
            finished()
            return
        }
        let capture = DerbyCapturedImage(image: image)
        let destination = self.destination
        let requestId = self.requestId
        let finished = self.finished
        DispatchQueue.global(qos: .userInitiated).async {
            do {
                let size = try writeJPEG(capture.image, to: destination)
                let filename = destination.lastPathComponent
                DispatchQueue.main.async {
                    finishCapture(
                        requestId: requestId,
                        status: 0,
                        url: destination,
                        filename: filename,
                        mediaType: "image/jpeg",
                        size: size
                    )
                    finished()
                }
            } catch {
                try? FileManager.default.removeItem(at: destination)
                DispatchQueue.main.async {
                    finishCapture(requestId: requestId, status: 2)
                    finished()
                }
            }
        }
    }
}

private final class DerbyScannerCaptureDelegate: NSObject, VNDocumentCameraViewControllerDelegate {
    private let requestId: UInt64
    private let destination: URL
    private let finished: () -> Void

    init(requestId: UInt64, destination: URL, finished: @escaping () -> Void) {
        self.requestId = requestId
        self.destination = destination
        self.finished = finished
    }

    func documentCameraViewControllerDidCancel(_ controller: VNDocumentCameraViewController) {
        controller.dismiss(animated: true)
        finishCapture(requestId: requestId, status: 1)
        finished()
    }

    func documentCameraViewController(
        _ controller: VNDocumentCameraViewController,
        didFinishWith scan: VNDocumentCameraScan
    ) {
        controller.dismiss(animated: true)
        guard scan.pageCount > 0 else {
            finishCapture(requestId: requestId, status: 2)
            finished()
            return
        }
        let capture = DerbyCapturedImage(image: scan.imageOfPage(at: 0))
        let destination = self.destination
        let requestId = self.requestId
        let finished = self.finished
        DispatchQueue.global(qos: .userInitiated).async {
            do {
                let size = try writeJPEG(capture.image, to: destination)
                let filename = destination.lastPathComponent
                DispatchQueue.main.async {
                    finishCapture(
                        requestId: requestId,
                        status: 0,
                        url: destination,
                        filename: filename,
                        mediaType: "image/jpeg",
                        size: size
                    )
                    finished()
                }
            } catch {
                try? FileManager.default.removeItem(at: destination)
                DispatchQueue.main.async {
                    finishCapture(requestId: requestId, status: 2)
                    finished()
                }
            }
        }
    }

    func documentCameraViewController(
        _ controller: VNDocumentCameraViewController,
        didFailWithError error: Error
    ) {
        controller.dismiss(animated: true)
        finishCapture(requestId: requestId, status: 2)
        finished()
    }
}

@_cdecl("derby_ios_attachment_source_available")
func derbyIosAttachmentSourceAvailable(_ kind: UInt32) -> Bool {
    MainActor.assumeIsolated {
        DerbyAttachmentCapture.shared.available(kind)
    }
}

@_cdecl("derby_ios_present_attachment_source")
func derbyIosPresentAttachmentSource(_ requestId: UInt64, _ kind: UInt32) -> Bool {
    MainActor.assumeIsolated {
        DerbyAttachmentCapture.shared.present(requestId: requestId, kind: kind)
    }
}

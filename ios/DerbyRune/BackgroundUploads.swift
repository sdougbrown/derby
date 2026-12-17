import Foundation

private let derbyMaxUploadJSONBytes = 64 * 1024

/// Hosts the background `URLSession` that carries attachment PUTs while Derby is
/// suspended. Results return to the Rust transfer worker through one C callback;
/// the OS completion handler is released after the session's events drain.
final class DerbyBackgroundUploadManager: NSObject, URLSessionDataDelegate, URLSessionTaskDelegate {
    static let identifier = "com.sdougbrown.derby.attachments"
    static let shared = DerbyBackgroundUploadManager()

    private let lock = NSLock()
    private let schedulingQueue = DispatchQueue(label: "com.sdougbrown.derby.background-uploads")
    private var session: URLSession!
    private var waiters: [String: [UInt64]] = [:]
    private var knownUploads: Set<String> = []
    private var statusByTask: [Int: Int] = [:]
    private var bodyByTask: [Int: Data] = [:]
    private var overflowTasks: Set<Int> = []
    private var backgroundCompletion: (() -> Void)?

    private override init() {
        super.init()
        let configuration = URLSessionConfiguration.background(withIdentifier: Self.identifier)
        configuration.sessionSendsLaunchEvents = true
        configuration.waitsForConnectivity = true
        let queue = OperationQueue()
        queue.maxConcurrentOperationCount = 1
        queue.name = "DerbyBackgroundUploads"
        session = URLSession(configuration: configuration, delegate: self, delegateQueue: queue)
    }

    func beginPut(
        taskID: UInt64,
        uploadID: String,
        urlString: String,
        path: String,
        size: UInt64
    ) -> Bool {
        guard size > 0,
              let url = URL(string: urlString),
              let attributes = try? FileManager.default.attributesOfItem(atPath: path),
              (attributes[.type] as? FileAttributeType) == .typeRegular,
              let actual = attributes[.size] as? NSNumber,
              actual.uint64Value == size else {
            return false
        }
        var request = URLRequest(url: url)
        request.httpMethod = "PUT"
        request.setValue("application/octet-stream", forHTTPHeaderField: "Content-Type")
        request.setValue(String(size), forHTTPHeaderField: "Content-Length")
        let fileURL = URL(fileURLWithPath: path)

        lock.lock()
        waiters[uploadID, default: []].append(taskID)
        let first = knownUploads.insert(uploadID).inserted
        lock.unlock()
        guard first else { return true }

        schedulingQueue.async { [weak self] in
            guard let self else { return }
            self.session.getAllTasks { tasks in
                if tasks.contains(where: {
                    $0.taskDescription == uploadID
                        && ($0.state == .running || $0.state == .suspended)
                }) {
                    return
                }
                let task = self.session.uploadTask(with: request, fromFile: fileURL)
                task.taskDescription = uploadID
                task.resume()
            }
        }
        return true
    }

    func handleBackgroundEvents(completionHandler: @escaping () -> Void) {
        lock.lock()
        let previous = backgroundCompletion
        backgroundCompletion = completionHandler
        lock.unlock()
        if let previous {
            DispatchQueue.main.async { previous() }
        }
    }

    func urlSession(
        _ session: URLSession,
        dataTask: URLSessionDataTask,
        didReceive response: URLResponse,
        completionHandler: @escaping (URLSession.ResponseDisposition) -> Void
    ) {
        let status = (response as? HTTPURLResponse)?.statusCode ?? 0
        lock.lock()
        statusByTask[dataTask.taskIdentifier] = status
        lock.unlock()
        completionHandler(.allow)
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        lock.lock()
        let identifier = dataTask.taskIdentifier
        if overflowTasks.contains(identifier) {
            lock.unlock()
            return
        }
        var body = bodyByTask[identifier] ?? Data()
        if body.count + data.count > derbyMaxUploadJSONBytes {
            bodyByTask.removeValue(forKey: identifier)
            overflowTasks.insert(identifier)
        } else {
            body.append(data)
            bodyByTask[identifier] = body
        }
        lock.unlock()
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        let identifier = task.taskIdentifier
        let uploadID = task.taskDescription ?? ""
        lock.lock()
        var status = statusByTask.removeValue(forKey: identifier) ?? 0
        let body = bodyByTask.removeValue(forKey: identifier) ?? Data()
        let overflow = overflowTasks.remove(identifier) != nil
        let taskIDs = waiters.removeValue(forKey: uploadID) ?? []
        knownUploads.remove(uploadID)
        lock.unlock()

        if error != nil || overflow || body.count > derbyMaxUploadJSONBytes {
            status = 0
        }
        for taskID in taskIDs {
            finish(taskID: taskID, status: status, body: status > 0 ? body : Data())
        }
    }

    func urlSessionDidFinishEvents(forBackgroundURLSession session: URLSession) {
        lock.lock()
        let completion = backgroundCompletion
        backgroundCompletion = nil
        lock.unlock()
        guard let completion else { return }
        DispatchQueue.main.async { completion() }
    }

    private func finish(taskID: UInt64, status: Int, body: Data) {
        if status > 0 && !body.isEmpty && body.count <= derbyMaxUploadJSONBytes {
            body.withUnsafeBytes { buffer in
                let pointer = buffer.bindMemory(to: UInt8.self).baseAddress
                derby_ios_background_put_finish(taskID, Int32(status), pointer, body.count)
            }
        } else {
            derby_ios_background_put_finish(taskID, Int32(max(status, 0)), nil, 0)
        }
    }
}

@_cdecl("derby_ios_background_put")
func derbyIosBackgroundPut(
    _ taskID: UInt64,
    _ uploadID: UnsafePointer<CChar>?,
    _ url: UnsafePointer<CChar>?,
    _ path: UnsafePointer<CChar>?,
    _ size: UInt64
) -> Bool {
    guard let uploadID, let url, let path else { return false }
    return DerbyBackgroundUploadManager.shared.beginPut(
        taskID: taskID,
        uploadID: String(cString: uploadID),
        urlString: String(cString: url),
        path: String(cString: path),
        size: size
    )
}

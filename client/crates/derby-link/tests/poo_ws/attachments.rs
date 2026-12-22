use super::*;
use derby_link::Transfer;
use derby_state::submission::{
    Record, Refusal as InputRefusal,
    upload::{File, Operation, Remote, State as UploadState},
};

const PNG: &[u8] = &[
    137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 13, 73, 72, 68, 82, 0, 0, 0, 1, 0, 0, 0, 1, 8, 4, 0,
    0, 0, 181, 28, 12, 2, 0, 0, 0, 11, 73, 68, 65, 84, 120, 218, 99, 252, 255, 31, 0, 3, 3, 2, 0,
    239, 163, 118, 25, 0, 0, 0, 0, 73, 69, 78, 68, 174, 66, 96, 130,
];

fn persist<C: Fn() -> Duration, R: FnMut() -> u64>(
    driver: &mut Driver<NativeLink, C, R>,
    dir: &Path,
) -> Record {
    let [Effect::PersistSubmission(record)]: [_; 1] =
        driver.take_submission_effects().try_into().unwrap()
    else {
        panic!("missing draft snapshot")
    };
    let mut temp = tempfile::NamedTempFile::new_in(dir).unwrap();
    serde_json::to_writer(&mut temp, &record).unwrap();
    temp.as_file().sync_all().unwrap();
    temp.persist(dir.join(record.submission_id())).unwrap();
    driver.submission_persisted(&record.persistence_id());
    record
}

#[test]
fn derbyd_retains_published_input_and_preserves_refused_drafts() {
    for images in [true, false] {
        let Some(Loopback {
            _host,
            root,
            addr,
            wait,
            signal,
            ..
        }) = loopback(images)
        else {
            return;
        };
        let link =
            NativeLink::for_loopback_test(&format!("ws://{addr}/ws"), CAPACITY, Some("fixture"))
                .unwrap();
        let transfer = link.transfer().unwrap();
        let now = Cell::new(Duration::ZERO);
        let mut d = driver(link, &now, &signal);
        wait.until("initialize", || {
            d.pump();
            attached(d.state()).then_some(())
        });
        let CallResult::SessionCreate(info) = call(
            &wait,
            &mut d,
            Method::SessionCreate,
            json!({"working_dir":"-"}),
        ) else {
            panic!()
        };
        let sid = info.session_id;
        let file = File {
            filename: "test.png".into(),
            media_type: "image/png".into(),
            size_bytes: PNG.len() as u64,
        };
        d.dispatch(|store, _| {
            (
                (),
                vec![
                    store
                        .draft_input(
                            StoreCommand::Request {
                                method: Method::RunPrompt,
                                params: json!({"session_id":sid,"text":"look"}),
                            },
                            vec![file.clone()],
                        )
                        .unwrap(),
                ],
            )
        })
        .unwrap();
        let record = persist(&mut d, root.path());
        let id = record.submission_id();
        if images {
            let request = d.next_upload(id).unwrap();
            let (request, result) = transfer
                .upload(request, None)
                .recv_timeout(wait.remaining("reserve interrupted upload"))
                .unwrap();
            d.upload_reply(request, result);
            let saved = persist(&mut d, root.path());
            let upload = &saved.uploads()[0];
            let blob = upload.upload_id.as_ref().unwrap();
            let put = d.next_upload(id).unwrap();
            assert_eq!(put.operation(), &Operation::Put(blob.clone()));
            let mut tcp =
                TcpStream::connect_timeout(&addr.parse().unwrap(), wait.remaining("partial PUT"))
                    .unwrap();
            tcp.set_write_timeout(Some(wait.remaining("partial PUT")))
                .unwrap();
            write!(tcp,"PUT /api/v1/uploads/{blob} HTTP/1.1\r\nHost: {addr}\r\nX-Test-Owner: fixture\r\nContent-Type: application/octet-stream\r\nContent-Length: {}\r\n\r\npartial",PNG.len()).unwrap();
            tcp.shutdown(std::net::Shutdown::Write).unwrap();
            tcp.set_read_timeout(Some(wait.remaining("server detects short read")))
                .unwrap();
            let mut byte = [0];
            tcp.read_exact(&mut byte).unwrap();
            drop(tcp);
            drop(put);
            let check = d.next_upload(id).unwrap();
            assert_eq!(check.operation(), &Operation::Status(blob.clone()));
            let (check, result) = transfer
                .upload(check, None)
                .recv_timeout(wait.remaining("interrupted PUT status"))
                .unwrap();
            assert_eq!(result.as_ref().unwrap().state, Remote::WriteFailed);
            d.upload_reply(check, result);
            assert_eq!(
                persist(&mut d, root.path()).uploads()[0].state,
                UploadState::NeedsReupload
            );
            assert!(d.next_upload(id).is_none());
            d.dispatch(|s, _| ((), vec![s.reupload(id, &upload.local_id, file).unwrap()]))
                .unwrap();
            persist(&mut d, root.path());
        }
        let reserve = d.next_upload(id).unwrap();
        let (reserve, result) = transfer
            .upload(reserve, None)
            .recv_timeout(wait.remaining("reserve"))
            .unwrap();
        let blob = result.as_ref().unwrap().id.clone();
        d.upload_reply(reserve, result);
        persist(&mut d, root.path());
        let mut file = tempfile::tempfile().unwrap();
        file.write_all(PNG).unwrap();
        let put = d.next_upload(id).unwrap();
        let (put, result) = transfer
            .upload(put, Some(file))
            .recv_timeout(wait.remaining("publish"))
            .unwrap();
        assert_eq!(result.as_ref().unwrap().state, Remote::Published);
        d.upload_reply(put, result);
        persist(&mut d, root.path());
        d.dispatch(|s, _| ((), vec![s.send_draft(&sid, id).unwrap()]))
            .unwrap();
        let sent = persist(&mut d, root.path());
        assert_eq!(sent.params()["attachments"], json!([{"blob_id":blob}]));
        wait.until("submission outcome", || {
            d.pump();
            if !d
                .store()
                .session(&sid)
                .unwrap()
                .submission()
                .unresolved_records()
                .any(|r| r.submission_id() == id)
            {
                return Some(());
            }
            if !images
                && matches!(
                    d.store().session(&sid).unwrap().submission().status(),
                    Some(Status::Persisting)
                )
            {
                persist(&mut d, root.path());
                return Some(());
            }
            None
        });
        let submission = d.store().session(&sid).unwrap().submission();
        if images {
            assert!(matches!(submission.status(), Some(Status::Accepted { .. })));
            let meta = loop {
                let meta = transfer
                    .status(&blob)
                    .recv_timeout(wait.remaining("retention"))
                    .unwrap()
                    .unwrap();
                if meta.state == Remote::Retained {
                    break meta;
                }
                assert_eq!(meta.state, Remote::Published);
            };
            assert_eq!(
                transfer
                    .media(&meta.media_id.unwrap())
                    .recv_timeout(wait.remaining("media"))
                    .unwrap()
                    .unwrap(),
                PNG
            );
        } else {
            assert_eq!(submission.status(), Some(Status::Ready));
            assert_eq!(
                submission.draft().unwrap().refusal(),
                Some(&InputRefusal::UnsupportedAttachment)
            );
            assert_eq!(submission.draft().unwrap().params(), sent.params());
        }
    }
}

#[cfg(unix)]
#[test]
fn derbyd_lock_requires_explicit_load_even_after_release() {
    let Some(Loopback {
        _host,
        root,
        addr,
        wait,
        signal,
        ..
    }) = loopback(false)
    else {
        return;
    };
    let now = Cell::new(Duration::ZERO);
    let mut d = client(&addr, Some("fixture"), &now, &signal);
    wait.until("initialize", || {
        d.pump();
        attached(d.state()).then_some(())
    });
    let CallResult::SessionCreate(info) = call(
        &wait,
        &mut d,
        Method::SessionCreate,
        json!({"working_dir":"-"}),
    ) else {
        panic!()
    };
    let id = info.session_id;
    call(
        &wait,
        &mut d,
        Method::SessionClose,
        json!({"session_id":id}),
    );
    let mut holder=Process::start(Command::new("python3").arg("-c").arg("import sys,fcntl; f=open(sys.argv[1],'a'); fcntl.flock(f,fcntl.LOCK_EX); print('locked',flush=True); sys.stdin.read(1)").arg(root.path().join("poo").join(format!("{id}.lock"))).stdin(Stdio::piped())).unwrap();
    holder.output(&wait, "flock", |mut out| {
        let mut line = [0; 7];
        out.read_exact(&mut line)?;
        assert_eq!(&line, b"locked\n");
        Ok(())
    });
    d.dispatch(|s, _| ((), vec![s.load(&id).unwrap()])).unwrap();
    wait.until("session_locked", || {
        d.pump();
        d.store().session(&id).unwrap().locked().then_some(())
    });
    drop(holder);
    call(&wait, &mut d, Method::SessionList, json!({}));
    assert!(d.store().session(&id).unwrap().locked());
    d.dispatch(|s, _| ((), vec![s.load(&id).unwrap()])).unwrap();
    wait.until("load after release", || {
        d.pump();
        d.store().session(&id).unwrap().subscribed().then_some(())
    });
}

#[cfg(unix)]
#[test]
fn derbyd_local_initializes_and_publishes_over_one_unix_endpoint() {
    use std::os::unix::fs::PermissionsExt;

    let (signal, wake) = mpsc::sync_channel(1);
    let wait = Wait {
        end: Instant::now() + BUDGET,
        wake,
    };
    let repo = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../..")
        .canonicalize()
        .unwrap();
    let root = tempfile::tempdir().unwrap();
    let home = root.path().canonicalize().unwrap();
    fs::set_permissions(&home, fs::Permissions::from_mode(0o700)).unwrap();
    let binary = home.join("derbyd");
    let Some(status) = build_derbyd(&wait, &repo, &binary) else {
        return;
    };
    assert!(status.success(), "Go host build: {status}");
    let Some(poo) = start_poo_server(&wait) else {
        return;
    };
    let socket = home.join("s");
    let mut host = Process::start(
        Command::new(binary)
            .arg("--home")
            .arg(&home)
            .args(["serve", "--local-socket"])
            .arg(&socket)
            .env("DERBY_STATE_ROOT", home.join("data"))
            .env("HOME", &home)
            .env("XDG_CONFIG_HOME", &home)
            .env("POO_SERVER", &poo.socket)
            .env_remove("POO_SETTINGS"),
    )
    .unwrap();
    let endpoint = format!("unix:{}", socket.display());
    let ready = host.output(&wait, "local readiness", |stdout| {
        let mut line = String::new();
        BufReader::new(stdout).read_line(&mut line)?;
        Ok(line)
    });
    assert_eq!(ready, format!("listening on {endpoint}\n"));
    let link = NativeLink::new(&endpoint, CAPACITY).unwrap();
    let transfer = link.transfer().unwrap();
    let now = Cell::new(Duration::ZERO);
    let mut d = driver(link, &now, &signal);
    wait.until("local initialize", || {
        d.pump();
        attached(d.state()).then_some(())
    });
    let CallResult::SessionCreate(info) = call(
        &wait,
        &mut d,
        Method::SessionCreate,
        json!({"working_dir":"-"}),
    ) else {
        panic!()
    };
    d.dispatch(|store, _| {
        let draft = store
            .draft_input(
                StoreCommand::Request {
                    method: Method::RunPrompt,
                    params: json!({"session_id":info.session_id,"text":"look"}),
                },
                vec![File {
                    filename: "test.png".into(),
                    media_type: "image/png".into(),
                    size_bytes: PNG.len() as u64,
                }],
            )
            .unwrap();
        ((), vec![draft])
    })
    .unwrap();
    let record = persist(&mut d, &home);
    let id = record.submission_id();
    let reserve = d.next_upload(id).unwrap();
    let (request, result) = transfer
        .upload(reserve, None)
        .recv_timeout(wait.remaining("local reserve"))
        .unwrap();
    let blob = result.as_ref().unwrap().id.clone();
    d.upload_reply(request, result);
    persist(&mut d, &home);
    let mut file = tempfile::tempfile().unwrap();
    file.write_all(PNG).unwrap();
    let put = d.next_upload(id).unwrap();
    assert_eq!(put.operation(), &Operation::Put(blob.clone()));
    let (_, published) = transfer
        .upload(put, Some(file))
        .recv_timeout(wait.remaining("local PUT"))
        .unwrap();
    assert_eq!(published.unwrap().state, Remote::Published);
    let status = transfer
        .status(&blob)
        .recv_timeout(wait.remaining("local GET"))
        .unwrap()
        .unwrap();
    assert_eq!(status.state, Remote::Published);
    let bytes = transfer
        .media(&status.media_id.unwrap())
        .recv_timeout(wait.remaining("local media"))
        .unwrap()
        .unwrap();
    assert_eq!(bytes, PNG);
}

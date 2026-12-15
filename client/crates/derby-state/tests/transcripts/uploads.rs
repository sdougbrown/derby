use super::{submission::*, *};
use derby_state::submission::{Record, Refusal, Status, Unavailable, upload::*};

pub(super) const ID: &str = "upl_1234567890abcdef";
fn file() -> File {
    File {
        filename: "file.png".into(),
        media_type: "image/png".into(),
        size_bytes: 68,
    }
}
fn metadata(state: Remote) -> Metadata {
    Metadata {
        id: ID.into(),
        state,
        size_bytes: 68,
        media_type: file().media_type,
        media_id: None,
    }
}
fn persist(c: &mut Client, effect: Command) -> Record {
    let record = persistence(effect);
    assert!(c.store.next_upload(record.submission_id()).is_none());
    assert!(
        c.store
            .submission_persisted(&record.persistence_id())
            .is_none()
    );
    record
}
fn draft(c: &mut Client, input: Command) -> Record {
    let effect = c.store.draft_input(input, vec![file()]).unwrap();
    persist(c, effect)
}
fn complete(c: &mut Client, request: Request, state: Remote) -> Record {
    let effect = c.store.upload_reply(request, Ok(metadata(state))).unwrap();
    persist(c, effect)
}
pub(super) fn published(c: &mut Client, input: Command) -> Command {
    let record = draft(c, input);
    let id = record.submission_id();
    let reserve = c.store.next_upload(id).unwrap();
    assert_eq!(reserve.operation(), &Operation::Reserve);
    complete(c, reserve, Remote::Reserved);
    let put = c.store.next_upload(id).unwrap();
    assert_eq!(put.operation(), &Operation::Put(ID.into()));
    complete(c, put, Remote::Published);
    let record = persistence(c.store.send_draft("s", id).unwrap());
    assert_eq!(record.submission_id(), id);
    c.store
        .submission_persisted(&record.persistence_id())
        .unwrap()
}

pub(super) fn verify_after_unknown(c: &mut Client, id: &str) {
    assert_eq!(
        c.store.resend_input("s", id).unwrap_err(),
        Unavailable::AttachmentsNotReady
    );
    let status = c.store.next_upload(id).unwrap();
    assert_eq!(status.operation(), &Operation::Status(ID.into()));
    assert!(
        c.store
            .upload_reply(status, Ok(metadata(Remote::Retained)))
            .is_none()
    );
    assert!(c.store.retry_due(c.connection).is_empty());
}

#[test]
fn unsupported_model_refusal_survives_restart_with_the_image() {
    let mut c = open();
    let command = published(&mut c, input(Method::RunPrompt, "look"));
    let id = submission_id(&command);
    let send = c.dispatch(&command);
    let [effect]: [_; 1] = c.error(send, "unsupported_attachment").try_into().unwrap();
    let record = persist(&mut c, effect);
    for client in [&c, &restart(record)] {
        let submission = client.session().submission();
        assert_eq!(submission.status(), Some(Status::Ready));
        let draft = submission.draft().unwrap();
        assert_eq!(draft.refusal(), Some(&Refusal::UnsupportedAttachment));
        assert_eq!(draft.submission_id(), id);
        assert_eq!(draft.uploads()[0].upload_id.as_deref(), Some(ID));
    }
    assert!(c.store.retry_due(c.connection).is_empty());
    let retry = persistence(c.store.send_draft("s", id).unwrap());
    let send = c
        .store
        .submission_persisted(&retry.persistence_id())
        .unwrap();
    assert_eq!(send.request_parts(), command.request_parts());
}

#[test]
fn unsupported_capability_and_mime_refusal_keep_the_draft() {
    let mut c = Client::new();
    c.store.initialized(c.connection,serde_json::from_value(json!({"attach":true,"input_submissions":true,"live_state":true,"decider":false,"compaction":false,"feeds":true,"history_origin":true,"jobs":true})).unwrap());
    c.create();
    let record = draft(&mut c, input(Method::RunPrompt, "look"));
    let id = record.submission_id();
    assert_eq!(
        c.store.send_draft("s", id).unwrap_err(),
        Unavailable::AttachmentRefsUnsupported
    );
    assert_eq!(c.session().submission().draft(), Some(&record));
    let mut c = open();
    let record = draft(&mut c, input(Method::RunPrompt, "look"));
    let id = record.submission_id();
    let reserve = c.store.next_upload(id).unwrap();
    let failure = Failure::Server {
        status: 415,
        code: "unsupported_media_type".into(),
    };
    let effect = c.store.upload_reply(reserve, Err(failure.clone())).unwrap();
    persist(&mut c, effect);
    assert_eq!(
        c.store.send_draft("s", id).unwrap_err(),
        Unavailable::UploadRefused(failure)
    );
    assert!(c.store.next_upload(id).is_none());
    assert_eq!(
        c.session().submission().draft().unwrap().uploads()[0].file,
        file()
    );
}

#[test]
fn expired_unknown_and_failed_uploads_require_a_fresh_selection() {
    for status in [
        Ok(metadata(Remote::Expired)),
        Ok(metadata(Remote::WriteFailed)),
        Ok(metadata(Remote::Reserved)),
        Err(Failure::Server {
            status: 404,
            code: "not_found".into(),
        }),
    ] {
        let mut c = open();
        let record = draft(&mut c, input(Method::RunPrompt, "look"));
        let id = record.submission_id();
        let reserve = c.store.next_upload(id).unwrap();
        complete(&mut c, reserve, Remote::Reserved);
        let put = c.store.next_upload(id).unwrap();
        drop(put);
        let check = c.store.next_upload(id).unwrap();
        assert_eq!(check.operation(), &Operation::Status(ID.into()));
        let effect = c.store.upload_reply(check, status).unwrap();
        let saved = persist(&mut c, effect);
        let old = &saved.uploads()[0];
        assert_eq!(old.state, State::NeedsReupload);
        assert!(c.store.next_upload(id).is_none());
        let effect = c.store.reupload(id, &old.local_id, file()).unwrap();
        let new = persist(&mut c, effect);
        assert_ne!(new.uploads()[0].local_id, old.local_id);
        assert_eq!(
            c.store.next_upload(id).unwrap().operation(),
            &Operation::Reserve
        );
    }
}

#[test]
fn upload_reply_drop_restart_send_orderings() {
    // Enumerate every five-step schedule; send is probed at every boundary,
    // including before persistence and while another request owns the transfer.
    for mut schedule in 0..4usize.pow(5) {
        let mut c = open();
        let mut saved = draft(&mut c, input(Method::RunPrompt, "look"));
        let id = saved.submission_id().to_owned();
        let key = saved.uploads()[0].local_id.clone();
        let mut put = false;
        let mut published = false;
        let mut check = false;
        for _ in 0..6 {
            if published {
                let sent = persistence(c.store.send_draft("s", &id).unwrap());
                assert_eq!(sent.params()["attachments"], json!([{"blob_id":ID}]));
                assert_eq!(sent.submission_id(), id);
                break;
            }
            assert_eq!(
                c.store.send_draft("s", &id).unwrap_err(),
                Unavailable::AttachmentsNotReady
            );
            let Some(request) = c.store.next_upload(&id) else {
                break;
            };
            assert!(c.store.next_upload(&id).is_none());
            assert!(c.store.send_draft("s", &id).is_err());
            if check {
                assert_eq!(request.operation(), &Operation::Status(ID.into()));
            }
            assert_eq!(request.upload().local_id, key);
            let remote = match request.operation() {
                Operation::Reserve => Remote::Reserved,
                Operation::Put(_) => {
                    assert!(!put);
                    put = true;
                    Remote::Published
                }
                Operation::Status(_) if put => Remote::Published,
                Operation::Status(_) => Remote::Reserved,
            };
            let event = schedule % 4;
            schedule /= 4;
            match event {
                0 => {
                    published = remote == Remote::Published;
                    check = request.upload().state == State::RecoverReservation;
                    saved = complete(&mut c, request, remote);
                }
                1 => {
                    check = request.operation() != &Operation::Reserve;
                    drop(request);
                }
                2 => {
                    check = saved.uploads()[0].upload_id.is_some();
                    c = restart(saved.clone());
                    c.initialize_features(true, None, true);
                    c.create();
                    assert!(
                        c.store
                            .upload_reply(request, Ok(metadata(remote)))
                            .is_none()
                    );
                }
                _ => {
                    check = request.operation() != &Operation::Reserve;
                    let effect = c
                        .store
                        .upload_reply(request, Err(Failure::Interrupted))
                        .unwrap();
                    saved = persist(&mut c, effect);
                }
            }
        }
    }
}

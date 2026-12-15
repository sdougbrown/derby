use crate::{
    State,
    composer::control,
    draft::{AttachmentAction, Draft, Upload},
    model::Action,
};
use derby_theme::ComposerStyle;
use rune::{El, SurfaceFit, col, el, icon, row, text};
use rune_kit_core::{Kit, Spinner};

pub fn view(s: &State, k: &Kit, style: &ComposerStyle, id: &str, draft: &Draft) -> El {
    let mut tray = row()
        .key(format!("tray-{id}"))
        .role("group")
        .label("Attachments")
        .scroll_x()
        .scroll_x_wheel(true)
        .w_full()
        .gap(8.0)
        .py(8.0);
    for a in &draft.attachments {
        let name = &a.filename;
        let local = &a.local_id;
        let (status, color, retry) = match &a.upload {
            Upload::Uploading => ("Uploading", style.busy, None),
            Upload::Ready { .. } if draft.unsupported() => ("Unsupported", style.refusal, None),
            Upload::Ready { .. } if a.upload.reference().is_some() => ("Ready", style.ready, None),
            Upload::NeedsReupload | Upload::Ready { .. } => (
                "Expired",
                style.warning,
                Some(("Re-upload", AttachmentAction::Reupload(local.clone()))),
            ),
            Upload::Failed => (
                "Upload failed",
                style.refusal,
                Some(("Retry", AttachmentAction::Retry(local.clone()))),
            ),
            Upload::Unsupported => ("Model doesn’t accept images", style.refusal, None),
        };
        let size = format!("{} KB", a.size_bytes.div_ceil(1024));
        let mut chip = row()
            .key(format!("attachment-{local}"))
            .role("group")
            .label(format!("{name}, {size}, {status}"))
            .center_y()
            .pl(12.0)
            .py(6.0)
            .gap(8.0)
            .radius(k.radius.md)
            .fill(style.chip)
            .border(1.0, style.border);
        if let Some(pixels) = s.previews.get(local) {
            chip = chip.child(
                el().role("image")
                    .label(name)
                    .size(44.0, 36.0)
                    .pixels_fit(pixels, SurfaceFit::Fit),
            );
        }
        let mut detail = row().role("status").label(status).center_y().gap(6.0);
        if matches!(a.upload, Upload::Uploading) {
            detail = detail
                .busy(true)
                .child(Spinner::new().size(14.0).color(color).build(k));
        }
        chip = chip.child(
            col()
                .child(
                    row()
                        .gap(8.0)
                        .child(
                            text(name)
                                .max_w(132.0)
                                .truncate()
                                .font(k.ty.ui_medium)
                                .color(k.c.text_base),
                        )
                        .child(text(size).font(k.ty.ui).color(k.c.text_muted)),
                )
                .child(detail.child(text(status).font(k.ty.ui).color(color))),
        );
        if draft.editable() {
            if let Some((label, action)) = retry {
                chip = chip.child(
                    control(
                        k,
                        style,
                        &format!("retry-{local}"),
                        label,
                        Action::Attachment(id.into(), action),
                    )
                    .label(format!("{label} {name}")),
                );
            }
            let remove = Action::Attachment(id.into(), AttachmentAction::Remove(local.clone()));
            chip = chip.child(
                row()
                    .key(format!("remove-{local}"))
                    .role("button")
                    .label(format!("Remove {name}"))
                    .size(style.target, style.target)
                    .center()
                    .radius(k.radius.md)
                    .hover_fill(k.c.hover)
                    .focusable(true)
                    .press_on_return()
                    .child(icon(k.glyph.close, 14.0).color(k.c.text_muted))
                    .on_press(move |s: &mut State| s.model.dispatch(remove.clone())),
            );
        } else {
            chip = chip.pr(12.0);
        }
        tray = tray.child(chip);
    }
    tray.child(el().grow(1.0))
}

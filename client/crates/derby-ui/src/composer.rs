use crate::{
    State,
    draft::MessageMode,
    model::{Action, Primary},
};
use derby_theme::ComposerStyle;
use rune::{Cx, El, Key, Tx, col, el, row, text};
use rune_kit_core::{Kit, SegmentedControl, TextArea};

impl MessageMode {
    const MODES: [Self; 3] = [Self::Steer, Self::FollowUp, Self::Interrupt];

    fn label(self) -> &'static str {
        match self {
            Self::Steer => "Steer",
            Self::FollowUp => "Follow-up",
            Self::Interrupt => "Interrupt",
        }
    }

    fn description(self) -> &'static str {
        match self {
            Self::Steer => "Guide the current run",
            Self::FollowUp => "Queue a message after this run",
            Self::Interrupt => "Stop the current run and send this message",
        }
    }
}

fn modes(k: &Kit, id: String, mode: MessageMode, target: f32, stacked: bool) -> El {
    let choices = MessageMode::MODES;
    let mut control = SegmentedControl::new(
        &choices.map(MessageMode::label),
        choices.iter().position(|m| *m == mode),
    )
    .label("Message mode")
    .segment_size(100.0, target)
    .on_pick(move |s: &mut State, i, _| {
        if let Some(draft) = s.model.draft_mut(&id)
            && !draft.sending()
        {
            draft.mode = choices[i];
        }
    });
    if stacked {
        control = control.width(None);
    }
    for (i, m) in choices.iter().enumerate() {
        control = control.description(i, m.description());
    }
    control.build(k).key("message-mode")
}

pub fn view(s: &State, k: &Kit, cx: &Cx<State>) -> El {
    let (width, height) = cx.window_size();
    let stacked = width < 900.0;
    let style = ComposerStyle::new(k, width <= 1024.0 || cx.touch_controls());
    let empty = Default::default();
    let draft = s.model.draft().unwrap_or(&empty);
    let id = s.model.selected().map_or("", |session| &session.id);
    let send = Action::Send(id.to_owned());
    let submit = send.clone();
    let editor = id.to_owned();
    let mut field_kit = k.clone();
    field_kit.c.text_faint = k.c.text_muted;
    let field = TextArea::new(&draft.edit)
        .plain()
        .label("Message")
        .placeholder("Message")
        .width(None)
        .auto_grow(1, if height < 500.0 { 2 } else { 6 })
        .wrap_anywhere()
        .read_only(draft.sending() || id.is_empty())
        .on_edit_opt(move |s: &mut State| s.model.draft_mut(&editor).map(|draft| &mut draft.edit))
        .on_submit(move |s: &mut State, _| s.model.dispatch(submit.clone()))
        .build(&field_kit)
        .key("message");
    let mode = s.model.working().then_some(draft.mode);
    let primary = s.model.primary() == Some(Primary::Send);
    let label = mode.map_or("Send", MessageMode::label);
    let enabled = draft.sendable();
    let mut button = row()
        .key("send")
        .role("button")
        .label(label)
        .description(mode.map_or("Send a new prompt", MessageMode::description))
        .h(style.target)
        .px(16.0)
        .center()
        .radius(k.radius.md)
        .focusable(enabled)
        .press_on_return()
        .disabled(!enabled)
        .child(text(label).font(k.ty.ui_medium).color(if primary {
            derby_theme::on_yellow()
        } else if enabled {
            k.c.text_base
        } else {
            k.c.text_muted
        }));
    button = if primary {
        button.fill(derby_theme::yellow())
    } else {
        button.fill(k.c.bg_base)
    };
    if enabled {
        button = button.on_press(move |s: &mut State| s.model.dispatch(send.clone()));
    }
    let mut panel = col()
        .key("composer")
        .role("group")
        .label("Composer")
        .w_full()
        .on_key_preview(|_: &mut State, event, tx: &mut Tx| {
            if event.key != Key::Escape {
                return false;
            }
            tx.focus("transcript", true);
            true
        })
        .fill(style.field)
        .radius(k.radius.lg)
        .border(
            1.0,
            if draft.edit.focused {
                style.focus
            } else {
                style.border
            },
        )
        .child(field);
    let mut actions = row().w_full().px(8.0).pb(8.0).gap(8.0).center_y();
    if draft.sending() {
        actions = actions.child(
            text("Sending")
                .font(k.ty.ui)
                .color(style.busy)
                .role("status")
                .label("Sending")
                .busy(true),
        );
    } else if let Some(mode) = mode {
        let picker = modes(k, id.into(), mode, style.target, stacked);
        if stacked {
            panel = panel.child(row().w_full().px(8.0).pb(8.0).child(picker));
        } else {
            actions = actions.child(picker);
        }
    }
    panel.child(actions.child(el().grow(1.0)).child(button))
}

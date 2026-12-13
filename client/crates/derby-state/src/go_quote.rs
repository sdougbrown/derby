//! Go's strconv.Quote for UTF-8 strings. Wire arguments are Rust strings,
//! so Go's separate escape path for invalid UTF-8 bytes is unreachable.

use std::fmt::Write;
use unicode_general_category::{GeneralCategory as Cat, get_general_category};

fn printable(c: char) -> bool {
    // Go's Unicode 15.0 IsPrint is L, M, N, P, S, and ASCII space.
    c == ' '
        || !matches!(
            get_general_category(c),
            Cat::Control
                | Cat::Format
                | Cat::PrivateUse
                | Cat::Surrogate
                | Cat::Unassigned
                | Cat::LineSeparator
                | Cat::ParagraphSeparator
                | Cat::SpaceSeparator
        )
}

const ESCAPES: &[(char, char)] = &[
    ('"', '"'),
    ('\\', '\\'),
    ('\x07', 'a'),
    ('\x08', 'b'),
    ('\x0c', 'f'),
    ('\n', 'n'),
    ('\r', 'r'),
    ('\t', 't'),
    ('\x0b', 'v'),
];

pub(crate) fn quote(text: &str) -> String {
    let mut out = String::with_capacity(text.len() + 2);
    out.push('"');
    for c in text.chars() {
        if let Some((_, escape)) = ESCAPES.iter().find(|(ch, _)| *ch == c) {
            out.push('\\');
            out.push(*escape);
        } else if printable(c) {
            out.push(c);
        } else {
            let code = u32::from(c);
            if c < ' ' || c == '\x7f' {
                write!(out, "\\x{code:02x}").unwrap();
            } else if code < 0x10000 {
                write!(out, "\\u{code:04x}").unwrap();
            } else {
                write!(out, "\\U{code:08x}").unwrap();
            }
        }
    }
    out.push('"');
    out
}

/// Recognize precisely one canonical %q string in a stock host message.
pub(crate) fn is_quoted(text: &str) -> bool {
    let Some(body) = text.strip_prefix('"').and_then(|s| s.strip_suffix('"')) else {
        return false;
    };
    let mut decoded = String::new();
    let mut chars = body.chars();
    while let Some(c) = chars.next() {
        if c != '\\' {
            decoded.push(c);
            continue;
        }
        let Some(escape) = chars.next() else {
            return false;
        };
        if let Some((c, _)) = ESCAPES.iter().find(|(_, code)| *code == escape) {
            decoded.push(*c);
        } else {
            let width = match escape {
                'x' => 2,
                'u' => 4,
                'U' => 8,
                _ => return false,
            };
            let code = (0..width).try_fold(0u32, |num, _| {
                Some((num << 4) | chars.next()?.to_digit(16)?)
            });
            let Some(c) = code.and_then(char::from_u32) else {
                return false;
            };
            decoded.push(c);
        }
    }
    quote(&decoded) == text
}

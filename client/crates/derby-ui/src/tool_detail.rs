//! Presentation of tool arguments: labelled fields with decoded values, code fences for
//! highlighted source, and a bash highlighter that also colours embedded Python heredocs.

use rune_kit_core::syntax::{Highlight, Highlighter, lang_for_path};
use serde_json::{Map, Value};

#[derive(Clone, Copy)]
pub(crate) enum FieldKind {
    Code(&'static str),
    Text,
}

pub(crate) struct Field {
    pub label: Option<String>,
    pub text: String,
    pub kind: FieldKind,
}

const ORDER: &[&str] = &[
    "path",
    "command",
    "agent",
    "query",
    "script",
    "prompt",
    "old",
    "new",
    "replace_all",
    "edits",
    "content",
    "url",
    "pattern",
    "timeout",
    "background",
];

fn label(key: &str) -> String {
    let mut chars = key.chars();
    match chars.next() {
        Some(first) => first.to_uppercase().collect::<String>() + &chars.as_str().replace('_', " "),
        None => String::new(),
    }
}

fn value_text(value: &Value) -> String {
    match value {
        Value::String(text) => text.clone(),
        other => serde_json::to_string_pretty(other).unwrap_or_default(),
    }
}

fn language(tool: &str, key: &str, args: &Map<String, Value>) -> Option<&'static str> {
    match (tool, key) {
        ("bash", "command") => Some("bash"),
        ("codemode", "script") => Some("javascript"),
        ("write", "content") => {
            let path = args.get("path")?.as_str()?;
            lang_for_path(path)
        }
        (_, "code" | "source") => Some("auto"),
        _ => None,
    }
}

fn fields_from(tool: &str, summary: &str, args: &Map<String, Value>) -> Vec<Field> {
    let mut display_tool = tool;
    let mut fields_map = args;
    if tool == "call_cli"
        && let Some(command) = args.get("command").and_then(Value::as_str)
    {
        display_tool = command;
        if let Some(nested) = args.get("args").and_then(Value::as_object) {
            fields_map = nested;
        }
    }
    let mut keys: Vec<&str> = ORDER
        .iter()
        .copied()
        .filter(|key| fields_map.contains_key(*key))
        .collect();
    let mut rest: Vec<&str> = fields_map
        .keys()
        .map(String::as_str)
        .filter(|key| !ORDER.contains(key))
        .collect();
    rest.sort_unstable();
    keys.extend(rest);

    let mut out = Vec::new();
    for key in keys {
        let value = &fields_map[key];
        if key == "description"
            && (tool == "bash" || value.as_str().is_some_and(|text| text == summary))
        {
            continue;
        }
        let text = value_text(value);
        let kind = language(display_tool, key, fields_map).map_or(FieldKind::Text, FieldKind::Code);
        out.push(Field {
            label: Some(label(key)),
            text,
            kind,
        });
    }
    out
}

/// Pretty fields for a tool call's arguments. Unrecognized or truncated JSON stays literal.
pub(crate) fn arguments(tool: &str, summary: &str, raw: &str) -> Vec<Field> {
    let Ok(Value::Object(args)) = serde_json::from_str::<Value>(raw) else {
        if raw.trim().is_empty() {
            return vec![];
        }
        return vec![Field {
            label: Some("Arguments".into()),
            text: raw.to_owned(),
            kind: FieldKind::Text,
        }];
    };
    fields_from(tool, summary, &args)
}

/// A Markdown fence whose delimiter cannot be closed by backticks in the source.
pub(crate) fn fence(source: &str, language: &str) -> String {
    let mut longest = 2usize;
    let mut run = 0usize;
    for ch in source.chars() {
        if ch == '`' {
            run += 1;
            longest = longest.max(run);
        } else {
            run = 0;
        }
    }
    let delimiter = "`".repeat(longest + 1);
    format!("{delimiter}{language}\n{source}\n{delimiter}")
}

/// Syntax highlighting for tool code, with shell heredocs passed to Python.
pub(crate) fn highlight(lang: Option<&str>, code: &str) -> Vec<Highlight> {
    if lang == Some("bash") {
        bash_highlights(code)
    } else {
        Highlighter::builtin().highlight(lang, code).to_vec()
    }
}

fn mentions_python(before: &str) -> bool {
    before
        .split(|c: char| !(c.is_ascii_alphanumeric() || c == '_'))
        .any(|word| word == "python" || word == "python3" || word.starts_with("python3."))
}

fn python_heredoc(line: &str) -> Option<(String, bool)> {
    let line = line.trim_start();
    if line.is_empty() || line.starts_with('#') {
        return None;
    }
    let (before, after) = line.split_once("<<")?;
    if !mentions_python(before) {
        return None;
    }
    let mut rest = after.trim_start();
    let strip_tabs = if let Some(stripped) = rest.strip_prefix('-') {
        rest = stripped.trim_start();
        true
    } else {
        false
    };
    let end = rest
        .find(|c: char| c.is_whitespace() || matches!(c, ';' | '|' | '&' | '<' | '>' | '(' | ')'))
        .unwrap_or(rest.len());
    let mut token = &rest[..end];
    if token.len() >= 2
        && ((token.starts_with('\'') && token.ends_with('\''))
            || (token.starts_with('"') && token.ends_with('"')))
    {
        token = &token[1..token.len() - 1];
    } else if let Some(stripped) = token.strip_prefix('\\') {
        token = stripped;
    }
    (!token.is_empty()).then(|| (token.to_owned(), strip_tabs))
}

fn push_segment(
    out: &mut Vec<Highlight>,
    highlighter: &Highlighter,
    lang: &str,
    code: &str,
    start: usize,
    end: usize,
) {
    if start >= end {
        return;
    }
    let source = &code[start..end];
    for (range, paint) in highlighter.highlight(Some(lang), source).iter() {
        if range.start < range.end {
            out.push((start + range.start..start + range.end, *paint));
        }
    }
}

fn bash_highlights(code: &str) -> Vec<Highlight> {
    let highlighter = Highlighter::builtin();
    let mut out = Vec::new();
    let mut shell_start = 0usize;
    let mut body: Option<(String, bool)> = None;
    let mut body_start = 0usize;
    let mut offset = 0usize;
    for line in code.split_inclusive('\n') {
        let start = offset;
        let end = offset + line.len();
        offset = end;
        if let Some((delimiter, strip_tabs)) = body.as_ref() {
            let mut content = line.trim_end_matches(['\r', '\n']);
            if *strip_tabs {
                content = content.trim_start_matches('\t');
            }
            if content == delimiter {
                push_segment(
                    &mut out,
                    &highlighter,
                    "bash",
                    code,
                    shell_start,
                    body_start,
                );
                push_segment(&mut out, &highlighter, "python", code, body_start, start);
                shell_start = start;
                body = None;
            }
        } else if let Some(found) = python_heredoc(line) {
            body = Some(found);
            body_start = end;
        }
    }
    if body.is_some() {
        push_segment(
            &mut out,
            &highlighter,
            "bash",
            code,
            shell_start,
            body_start,
        );
        push_segment(
            &mut out,
            &highlighter,
            "python",
            code,
            body_start,
            code.len(),
        );
    } else if shell_start < code.len() {
        push_segment(
            &mut out,
            &highlighter,
            "bash",
            code,
            shell_start,
            code.len(),
        );
    }
    out.sort_by_key(|(range, _)| (range.start, range.end));
    out
}

#[cfg(test)]
mod tests {
    use super::*;
    use rune_kit_core::syntax::{Paint, Syntax};

    #[test]
    fn bash_shows_only_the_command_without_its_description() {
        let fields = arguments(
            "bash",
            "Find files mentioning interrupt-and-prompt",
            r##"{"command":"grep -rn \"interrupt-and-prompt\" . -l | head -20","description":"Find files mentioning interrupt-and-prompt"}"##,
        );
        assert_eq!(fields.len(), 1);
        let field = &fields[0];
        assert_eq!(field.label.as_deref(), Some("Command"));
        assert_eq!(
            field.text,
            r#"grep -rn "interrupt-and-prompt" . -l | head -20"#
        );
        assert!(matches!(field.kind, FieldKind::Code("bash")));
        assert!(!field.text.contains("\\\""));
    }

    #[test]
    fn codemode_shows_a_javascript_script() {
        let fields = arguments(
            "codemode",
            "26 bytes of script",
            r#"{"script":"const answer = 42;\nprint(answer)"}"#,
        );
        assert_eq!(fields.len(), 1);
        assert_eq!(fields[0].text, "const answer = 42;\nprint(answer)");
        assert!(matches!(fields[0].kind, FieldKind::Code("javascript")));
    }

    #[test]
    fn generic_arguments_decode_strings_and_preserve_unknown_values() {
        let fields = arguments(
            "lookup",
            "Inspect",
            r#"{"path":"src/cache.rs","id":9007199254740993,"note":"line one\nline two"}"#,
        );
        assert_eq!(
            fields
                .iter()
                .map(|field| (field.label.as_deref().unwrap(), field.text.as_str()))
                .collect::<Vec<_>>(),
            [
                ("Path", "src/cache.rs"),
                ("Id", "9007199254740993"),
                ("Note", "line one\nline two"),
            ]
        );
    }

    #[test]
    fn truncated_or_non_json_arguments_stay_literal() {
        let fields = arguments(
            "delegate",
            "delegate",
            r#"{"prompt":"preview … 200 more characters"#,
        );
        assert_eq!(fields.len(), 1);
        assert_eq!(fields[0].label.as_deref(), Some("Arguments"));
        assert!(matches!(fields[0].kind, FieldKind::Text));
    }

    #[test]
    fn code_fences_survive_embedded_fences() {
        assert_eq!(
            fence("const fence = ```;", "javascript"),
            "````javascript\nconst fence = ```;\n````"
        );
    }

    #[test]
    fn bash_highlights_python_heredoc_bodies() {
        let code = "python3 - <<'PY'\nimport os\nprint('hi')\nPY\necho done\n";
        let highlights = highlight(Some("bash"), code);
        let import = code.find("import").unwrap();
        assert!(highlights.iter().any(|(range, paint)| {
            range.start <= import && import < range.end && *paint == Paint::Kind(Syntax::Keyword)
        }));
        let echo = code.find("echo").unwrap();
        assert!(
            highlights
                .iter()
                .any(|(range, _)| range.start <= echo && echo < range.end)
        );
    }

    #[test]
    fn non_bash_code_keeps_the_builtin_highlighter() {
        let highlights = highlight(Some("javascript"), "const answer = 42;");
        assert!(
            highlights
                .iter()
                .any(|(_, paint)| *paint == Paint::Kind(Syntax::Keyword))
        );
    }
}

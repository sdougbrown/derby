//! Finds the skill names a draft mentions, using the same rules as poo's
//! `ext/skill/mention`: a name stands as a word of its own, a leading slash
//! belongs to the mention, and paths, quotes and code spans stay literal.

pub(crate) fn is_word(c: char) -> bool {
    c.is_alphabetic() || c.is_numeric() || c == '-' || c == '_'
}

fn is_path(c: char) -> bool {
    matches!(c, '/' | '.' | '\\' | '~')
}

pub(crate) fn word_start(text: &str, start: usize) -> Option<usize> {
    let before = text[..start].chars().next_back();
    let Some(before) = before else {
        return Some(start);
    };
    if before == '/' {
        let slash = start - before.len_utf8();
        if slash == 0 {
            return Some(slash);
        }
        match text[..slash].chars().next_back() {
            Some(r) if is_word(r) || is_path(r) => return None,
            _ => return Some(slash),
        }
    }
    (!is_path(before)).then_some(start)
}

fn word_end(text: &str, end: usize) -> bool {
    let mut chars = text[end..].chars();
    let Some(after) = chars.next() else {
        return true;
    };
    match after {
        '/' | '\\' => false,
        '.' => !chars.next().is_some_and(is_word),
        _ => true,
    }
}

fn quoted(text: &str, start: usize, end: usize) -> bool {
    let before = text[..start].chars().next_back();
    let after = text[end..].chars().next();
    let closing = match before {
        Some('"') => '"',
        Some('\'') => '\'',
        Some('“') => '”',
        Some('‘') => '’',
        _ => return false,
    };
    start > 0 && end < text.len() && after == Some(closing)
}

fn inside(spans: &[(usize, usize)], at: usize) -> bool {
    spans.iter().any(|&(start, end)| start <= at && at < end)
}

fn run(text: &str, at: usize, byte: u8) -> usize {
    text[at..].bytes().take_while(|&b| b == byte).count()
}

fn line_start(text: &str, at: usize) -> bool {
    let start = text[..at].rfind('\n').map_or(0, |i| i + 1);
    at - start <= 3 && text[start..at].bytes().all(|b| b == b' ')
}

fn fence_end(text: &str, from: usize, byte: u8, n: usize) -> usize {
    let Some(next) = text[from..].find('\n') else {
        return text.len();
    };
    let mut at = from + next + 1;
    while at < text.len() {
        let end = text[at..].find('\n').map(|i| at + i);
        let line = end.map_or(&text[at..], |e| &text[at..e]);
        let spaces = line.bytes().take_while(|&b| b == b' ').count();
        if spaces <= 3 {
            let trimmed = &line[spaces..];
            let m = run(trimmed, 0, byte);
            if m >= n && trimmed[m..].trim().is_empty() {
                return end.map_or(text.len(), |e| e + 1);
            }
        }
        match end {
            Some(e) => at = e + 1,
            None => break,
        }
    }
    text.len()
}

fn closing_run(text: &str, from: usize, n: usize) -> Option<usize> {
    let bytes = text.as_bytes();
    let mut at = from;
    while at < bytes.len() {
        if bytes[at] != b'`' {
            at += 1;
            continue;
        }
        let m = run(text, at, b'`');
        if m == n {
            return Some(at);
        }
        at += m;
    }
    None
}

fn code_spans(text: &str) -> Vec<(usize, usize)> {
    let bytes = text.as_bytes();
    let mut spans = Vec::new();
    let mut at = 0;
    while at < bytes.len() {
        let byte = bytes[at];
        if byte != b'`' && byte != b'~' {
            at += 1;
            continue;
        }
        let n = run(text, at, byte);
        if n >= 3 && line_start(text, at) {
            let end = fence_end(text, at + n, byte, n);
            spans.push((at, end));
            at = end;
            continue;
        }
        if byte == b'`'
            && let Some(closing) = closing_run(text, at + n, n)
        {
            spans.push((at, closing + n));
            at = closing + n;
            continue;
        }
        at += n;
    }
    spans
}

pub(crate) fn find(text: &str, names: &[String]) -> Vec<(usize, usize)> {
    if names.is_empty() || text.is_empty() {
        return vec![];
    }
    let code = code_spans(text);
    let mut out = Vec::new();
    let mut chars = text.char_indices().peekable();
    while let Some((start, c)) = chars.next() {
        if !is_word(c) {
            continue;
        }
        let mut end = start + c.len_utf8();
        while let Some(&(i, next)) = chars.peek() {
            if !is_word(next) {
                break;
            }
            end = i + next.len_utf8();
            chars.next();
        }
        let name = &text[start..end];
        if !names.iter().any(|n| n == name) {
            continue;
        }
        let Some(mention_start) = word_start(text, start) else {
            continue;
        };
        if !word_end(text, end) || quoted(text, mention_start, end) || inside(&code, mention_start)
        {
            continue;
        }
        if !text[mention_start..].starts_with('/') && !name.contains(['-', '_']) {
            continue;
        }
        out.push((mention_start, end));
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    fn names(list: &[&str]) -> Vec<String> {
        list.iter().map(|s| (*s).to_owned()).collect()
    }

    #[test]
    fn matches_bare_and_slashed_mentions_but_not_paths_quotes_or_code() {
        let skills = names(&["release-checklist", "force-tags", "how"]);
        let text = r#"run release-checklist and /force-tags, not "release-checklist", docs/force-tags, `how` or /how, and how"#;
        let spans = find(text, &skills);
        let words: Vec<&str> = spans.iter().map(|&(s, e)| &text[s..e]).collect();
        assert_eq!(words, ["release-checklist", "/force-tags", "/how"]);
    }

    #[test]
    fn backticks_and_fences_hide_mentions() {
        let skills = names(&["release-checklist"]);
        assert!(find("`release-checklist`", &skills).is_empty());
        assert!(find("```\n/release-checklist\n```", &skills).is_empty());
    }
}

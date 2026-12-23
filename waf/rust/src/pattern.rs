use regex::bytes::{Regex, RegexBuilder};

/// Bytes of a compiled expression. The control plane already refuses the expensive ones.
const MAX_SIZE: usize = 10 << 20;

/// Compiles an expression written in the syntax of Go, which the control plane checked.
pub fn compile(text: &str) -> Result<Regex, String> {
    RegexBuilder::new(&translate(text)).size_limit(MAX_SIZE).build().map_err(|error| error.to_string())
}

/// Writes an expression of Go for the crate `regex`. The syntax is nearly the same, but
/// here \d, \w, \s and \b know other alphabets, a "{" has to start a repetition, and a
/// class can hold other classes and operators such as "&&".
fn translate(text: &str) -> String {
    let mut output = String::with_capacity(text.len());
    let mut rest = text;
    let mut in_class = false;
    while let Some(next) = rest.chars().next() {
        let length = if next == '\\' {
            escape(rest, in_class, &mut output)
        } else if in_class {
            class_character(rest, next, &mut in_class, &mut output)
        } else {
            character(rest, next, &mut in_class, &mut output)
        };
        rest = &rest[length..];
    }
    output
}

/// Each of these functions writes the start of the text and tells how much it read.
fn escape(rest: &str, in_class: bool, output: &mut String) -> usize {
    let Some(next) = rest[1..].chars().next() else {
        output.push('\\');
        return 1;
    };
    let ascii = match (next, in_class) {
        ('d', false) => "[0-9]",
        ('d', true) => "0-9",
        ('w', false) => "[0-9A-Za-z_]",
        ('w', true) => "0-9A-Za-z_",
        ('s', false) => r"[\t\n\f\r ]",
        ('s', true) => r"\t\n\f\r ",
        ('D', _) => "[^0-9]",
        ('W', _) => "[^0-9A-Za-z_]",
        ('S', _) => r"[^\t\n\f\r ]",
        ('b', false) => r"(?-u:\b)",
        ('B', false) => r"(?-u:\B)",
        ('Q', false) => {
            let (quoted, length) = match rest.find(r"\E") {
                Some(end) => (&rest[2..end], end + 2),
                None => (&rest[2..], rest.len()),
            };
            output.push_str(&regex::escape(quoted));
            return length;
        }
        ('x' | 'p' | 'P', _) if rest[2..].starts_with('{') => {
            let end = rest.find('}').map_or(rest.len(), |end| end + 1);
            output.push_str(&rest[..end]);
            return end;
        }
        _ => &rest[..1 + next.len_utf8()],
    };
    output.push_str(ascii);
    1 + next.len_utf8()
}

fn character(rest: &str, next: char, in_class: &mut bool, output: &mut String) -> usize {
    match next {
        '[' => {
            *in_class = true;
            // A "]" that comes first is a character of the class.
            let start = ["[^]", "[]", "[^"].into_iter().find(|start| rest.starts_with(start)).unwrap_or("[");
            output.push_str(&start.replace(']', r"\]"));
            return start.len();
        }
        '{' if !is_repetition(rest) => output.push_str(r"\{"),
        _ => output.push(next),
    }
    next.len_utf8()
}

fn class_character(rest: &str, next: char, in_class: &mut bool, output: &mut String) -> usize {
    match next {
        ']' => {
            *in_class = false;
            output.push(']');
        }
        '[' if rest.starts_with("[:") && rest.contains(":]") => {
            let end = rest.find(":]").map_or(rest.len(), |end| end + 2);
            output.push_str(&rest[..end]);
            return end;
        }
        '-' if rest.starts_with("--") => {
            // A range that ends with "-", or starts with it.
            let first = output.ends_with('[') || output.ends_with("[^");
            output.push_str(if first { r"\--" } else { r"-\-" });
            return 2;
        }
        '[' | '&' | '~' => {
            output.push('\\');
            output.push(next);
        }
        _ => output.push(next),
    }
    next.len_utf8()
}

fn is_repetition(rest: &str) -> bool {
    let Some(end) = rest.find('}') else { return false };
    let (least, most) = rest[1..end].split_once(',').unwrap_or((&rest[1..end], ""));
    let digits = |text: &str| text.bytes().all(|byte| byte.is_ascii_digit());
    !least.is_empty() && digits(least) && digits(most)
}

#[cfg(test)]
mod tests {
    use super::compile;

    #[test]
    fn reads_the_syntax_of_go() {
        for (pattern, matching, other) in [
            (r"^\d+$", "42", "٤٢"),
            (r"^\w$", "a", "é"),
            (r"^[\w-]+$", "a-b", "é"),
            (r"^[^\D]$", "4", "a"),
            (r"é\b", "éa", "é "),
            (r"%{a}", "%{a}", "%a"),
            (r"a{2}", "aa", "a{2}"),
            (r"a{,2}", "a{,2}", "aa"),
            (r"^[[a]$", "[", "b"),
            (r"^[a&&b]$", "&", "c"),
            (r"^[]a]$", "]", "b"),
            (r"^[^]a]$", "b", "]"),
            (r"^[[:alpha:]_]$", "_", "1"),
            (r"^[+--]$", ",", "a"),
            (r"^[--/]$", ".", "a"),
            (r"^\Qa.b\E$", "a.b", "axb"),
            (r"^\x{e9}\pL$", "éa", "é1"),
            (r"(?i)SQLMAP|nikto", "sqlmap", "curl"),
        ] {
            let expression = compile(pattern).unwrap_or_else(|error| panic!("{pattern}: {error}"));
            assert!(expression.is_match(matching.as_bytes()), "{pattern} on {matching}");
            assert!(!expression.is_match(other.as_bytes()), "{pattern} on {other}");
        }
        assert!(compile("(").is_err());
        assert!(compile("a\\").is_err());
    }
}

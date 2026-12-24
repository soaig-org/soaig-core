use jaq_core::{
    Compiler, Ctx, Vars,
    data::JustLut,
    load::{self, Arena, File, Loader},
    unwrap_valr,
};
use jaq_json::Val;
use serde::Serialize;

use crate::json;

/// They read the environment, where the gateway may have secrets, or act on the process.
const REMOVED: [&str; 7] = ["debug", "debug_empty", "env", "halt", "halt_error", "stderr", "stderr_empty"];

/// A filter in the language of jq.
pub struct Filter(jaq_core::Filter<JustLut<Val>>);

/// Why a text is not a filter, and where: both numbers start at 1.
#[derive(Debug, PartialEq, Serialize)]
pub struct Mistake {
    pub message: String,
    pub line: usize,
    pub column: usize,
}

/// Why a document has no result.
#[derive(Debug, PartialEq)]
pub enum Failure {
    /// The document is not JSON.
    Input(String),
    /// The filter does not give one JSON document. The text may hold values of the input.
    Result(String),
}

impl Filter {
    pub fn compile(code: &str) -> Result<Self, Mistake> {
        let kept = |name: &str| !REMOVED.contains(&name);
        let definitions = jaq_core::defs().chain(jaq_std::defs()).chain(jaq_json::defs());
        let functions = jaq_core::funs().chain(jaq_std::funs()).chain(jaq_json::funs());
        let arena = Arena::default();
        let modules = Loader::new(definitions.filter(|definition| kept(definition.name)))
            .load(&arena, File { code, path: () })
            .map_err(|errors| first(code, errors, |error| describe(code, error)))?;
        load::import(&modules, |_| Err::<(), _>("files cannot be read".to_owned()))
            .map_err(|errors| first(code, errors, |error| describe(code, error)))?;
        let compiled = Compiler::default()
            .with_funs(functions.filter(|function| kept(function.0)))
            .compile(modules)
            .map_err(|errors| {
                first(code, errors, |unknown| {
                    let (name, kind) = unknown.into_iter().next()?;
                    Some(Mistake::at(code, name, format!("unknown {} {name}", kind.as_str())))
                })
            })?;
        Ok(Self(compiled))
    }

    /// Gives the result for a document. A filter that gives none, or several, is wrong:
    /// they could not be sent.
    pub fn run(&self, input: &[u8]) -> Result<Vec<u8>, Failure> {
        json::write(&self.apply(input)?).map_err(Failure::Result)
    }

    /// The same, on several lines.
    pub fn run_pretty(&self, input: &[u8]) -> Result<String, Failure> {
        json::write_pretty(&self.apply(input)?).map_err(Failure::Result)
    }

    fn apply(&self, input: &[u8]) -> Result<Val, Failure> {
        let input = json::read(input).map_err(Failure::Input)?;
        let context = Ctx::<JustLut<Val>>::new(&self.0.lut, Vars::new([]));
        let mut results = self.0.id.run((context, input)).map(unwrap_valr);
        let fail = |text: &str| Failure::Result(text.to_owned());
        let result = results.next().ok_or_else(|| fail("the filter gives no result"))?;
        let result = result.map_err(|error| Failure::Result(error.to_string()))?;
        match results.next() {
            None => Ok(result),
            Some(_) => Err(fail("the filter gives several results: put it between [ and ] to make a list")),
        }
    }
}

impl Mistake {
    fn unexpected(code: &str, expected: &str, found: &str, part: &str) -> Self {
        let found = if found.is_empty() { "the end".to_owned() } else { format!("{found:?}") };
        Self::at(code, part, format!("expected {expected}, found {found}"))
    }

    /// `part` is a piece of `code`. Any other text means the end of the code.
    fn at(code: &str, part: &str, message: String) -> Self {
        let offset = (part.as_ptr() as usize).wrapping_sub(code.as_ptr() as usize);
        let before = code.get(..offset).unwrap_or(code);
        let line = before.rsplit('\n').next().unwrap_or_default();
        Self { message, line: before.matches('\n').count() + 1, column: line.chars().count() + 1 }
    }
}

/// The first error of the first file: there is only one file.
fn first<S, E>(code: &str, errors: load::Errors<S, (), E>, describe: impl Fn(E) -> Option<Mistake>) -> Mistake {
    let mistake = errors.into_iter().find_map(|(_, error)| describe(error));
    mistake.unwrap_or_else(|| Mistake::at(code, code, "this is not a filter".to_owned()))
}

fn describe(code: &str, error: load::Error<&str>) -> Option<Mistake> {
    Some(match error {
        load::Error::Io(errors) => {
            let (path, reason) = errors.into_iter().next()?;
            Mistake::at(code, path, reason)
        }
        load::Error::Lex(errors) => {
            let (expected, rest) = errors.into_iter().next()?;
            let found = rest.chars().next().map(String::from).unwrap_or_default();
            Mistake::unexpected(code, expected.as_str(), &found, rest)
        }
        load::Error::Parse(errors) => {
            let (expected, token) = errors.into_iter().next()?;
            Mistake::unexpected(code, expected.as_str(), token, token)
        }
    })
}

#[cfg(test)]
mod tests {
    use super::{Failure, Filter};

    fn run(code: &str, input: &str) -> Result<String, Failure> {
        let filter = Filter::compile(code).unwrap_or_else(|mistake| panic!("{code}: {mistake:?}"));
        filter.run(input.as_bytes()).map(|text| String::from_utf8(text).unwrap())
    }

    #[test]
    fn maps_a_document() {
        let order =
            r#"{"customer":{"name":"Marie"},"items":[{"price":49.9,"quantity":2},{"price":12.5,"quantity":1}]}"#;
        let code = "{ client: .customer.name, total: ([.items[] | .price * .quantity] | add) }";
        assert_eq!(run(code, order).unwrap(), r#"{"client":"Marie","total":112.3}"#);
        let filter = Filter::compile(".a").unwrap();
        assert_eq!(filter.run_pretty(br#"{"a":[1]}"#).unwrap(), "[\n  1\n]");
    }

    #[test]
    fn has_the_usual_functions() {
        for (code, input, expected) in [
            ("keys", r#"{"b":1,"a":2}"#, r#"["a","b"]"#),
            ("group_by(.k) | map(length)", r#"[{"k":1},{"k":2},{"k":1}]"#, "[2,1]"),
            ("del(.secret)", r#"{"secret":1,"a":2}"#, r#"{"a":2}"#),
            (".a // \"none\"", "{}", "\"none\""),
            ("sub(\"[0-9]+\"; \"#\")", "\"a12\"", "\"a#\""),
            ("@base64", "\"abc\"", "\"YWJj\""),
            ("todate", "0", "\"1970-01-01T00:00:00Z\""),
            ("nan, 1 | select(isnan)", "0", "null"),
            ("def f: . + 1; f | f", "1", "3"),
        ] {
            assert_eq!(run(code, input).unwrap(), expected, "{code}");
        }
    }

    #[test]
    fn says_where_the_mistake_is() {
        for (code, message, line, column) in [
            ("{ a: .b", "expected closing brace, found the end", 1, 8),
            ("{\n  \"é\": §\n}", "expected closing brace, found \"§\"", 2, 8),
            (".a |", "expected term, found the end", 1, 5),
            (".a\n| | .b", "expected term, found \"|\"", 2, 3),
            ("{ total: sum(.a) }", "unknown filter sum", 1, 10),
            ("$x", "unknown variable $x", 1, 1),
            ("", "expected term, found the end", 1, 1),
        ] {
            let mistake = Filter::compile(code).err().unwrap_or_else(|| panic!("{code} is accepted"));
            assert_eq!((&*mistake.message, mistake.line, mistake.column), (message, line, column), "{code}");
        }
    }

    #[test]
    fn cannot_reach_the_gateway() {
        for code in [
            "env",
            "$ENV",
            "halt",
            "halt_error",
            "debug",
            "stderr",
            "input",
            "inputs",
            "input_filename",
            "include \"a\"; .",
            "import \"/etc/passwd\" as $x; $x",
            "import \"a\" as a; a::b",
        ] {
            assert!(Filter::compile(code).is_err(), "{code}");
        }
    }

    #[test]
    fn needs_exactly_one_json_result() {
        for (code, input, reason) in [
            ("empty", "1", "no result"),
            (".[]", "[1,2]", "several results"),
            (".a.b", "{\"a\":1}", "cannot index"),
            ("error(\"stop\")", "1", "stop"),
            ("{(1 | tojson | tobytes): 1}", "1", "not a text"),
            ("tobytes", "\"a\"", "bytes"),
        ] {
            match run(code, input) {
                Err(Failure::Result(text)) => assert!(text.contains(reason), "{code}: {text}"),
                other => panic!("{code}: {other:?}"),
            }
        }
        assert!(matches!(run(".", "{"), Err(Failure::Input(_))));
    }
}

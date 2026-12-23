use zentinel_modsec::{
    parser::{Selection, VariableName, VariableSpec},
    variables::KeyRegex,
};

/// A part of the request, such as "ARGS", "ARGS:comment" or "ARGS:items.*.comment".
pub struct Field<'a> {
    text: &'a str,
    name: &'a str,
    variable: VariableName,
    key: Option<&'a str>,
}

impl<'a> Field<'a> {
    pub fn parse(text: &'a str) -> Result<Self, String> {
        let (name, key) = text.split_once(':').map_or((text, ""), |(name, key)| (name, key));
        let variable = VariableName::from_str(name)
            .filter(VariableName::is_implemented)
            .ok_or_else(|| format!("field {text:?} is not known"))?;
        // The key of a field that has a single value is ignored.
        let keyed = variable.is_collection() || variable == VariableName::Xml;
        Ok(Self { text, name, variable, key: Some(key).filter(|key| keyed && !key.is_empty()) })
    }

    /// What a rule has to read.
    pub fn target(&self) -> VariableSpec {
        let selection = self.key.map(|key| match self.expression(key) {
            // The engine knows two paths, "/*" and "//@*".
            _ if self.variable == VariableName::Xml => Selection::Key(key.to_owned()),
            Some(expression) => Selection::Regex(KeyRegex::new(&expression)),
            // The headers are kept in lower case.
            None if self.variable == VariableName::RequestHeaders => Selection::Key(key.to_ascii_lowercase()),
            None => Selection::Key(key.to_owned()),
        });
        VariableSpec { name: self.variable, selection, count_mode: false, exclusions: Vec::new() }
    }

    /// The same, as the text that takes the field away from a rule.
    pub fn exclusion(&self) -> String {
        match self.key {
            None => self.name.to_owned(),
            // The names that Coraza gives to the texts and to the attributes of a document.
            // Here, each of them has the name of its path, such as "XML:/order/@id".
            Some("/*") if self.variable == VariableName::Xml => r"XML:/\A(?:/[^/@][^/]*)+\z/".to_owned(),
            Some("//@*") if self.variable == VariableName::Xml => r"XML:/\/@[^/]*\z/".to_owned(),
            Some(key) => match self.expression(key) {
                Some(expression) => format!("{}:/{expression}/", self.name),
                None => self.text.to_owned(),
            },
        }
    }

    /// The expression for a key with "*". One that starts with "/" would be taken for an
    /// expression.
    fn expression(&self, key: &str) -> Option<String> {
        if !(key.contains('*') || key.starts_with('/')) {
            return None;
        }
        Some(format!(r"\A{}\z", regex::escape(key).replace(r"\*", ".*")))
    }
}

#[cfg(test)]
mod tests {
    use super::Field;

    #[test]
    fn writes_the_exclusion_of_a_field() {
        for (field, exclusion) in [
            ("ARGS", "ARGS"),
            ("ARGS:note", "ARGS:note"),
            ("ARGS:a.*.b", r"ARGS:/\Aa\..*\.b\z/"),
            ("ARGS:/.*/", r"ARGS:/\A/\..*/\z/"),
            ("XML:/*", r"XML:/\A(?:/[^/@][^/]*)+\z/"),
            ("REQUEST_FILENAME:a", "REQUEST_FILENAME"),
        ] {
            assert_eq!(Field::parse(field).unwrap().exclusion(), exclusion);
        }
        for field in ["NOTHING:a", ":*", ""] {
            assert!(Field::parse(field).is_err(), "{field:?}");
        }
    }
}

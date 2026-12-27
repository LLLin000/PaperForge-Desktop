//! Rich inline citation span AST and Word/WPS-safe RTF, HTML, Markdown, and Plain renderers.

use crate::styles::OutputFormat;
use std::fmt::Write as _;

/// Standard RTF header targeting Microsoft Word and Kingsoft WPS with UTF-8 codepage
/// and paired Latin (`Times New Roman`) + CJK (`SimSun`) font table entries.
pub const RTF_HEADER: &str =
    r"{\rtf1\ansi\ansicpg65001\deff0{\fonttbl{\f0 Times New Roman;}{\f1 SimSun;}}\f0\fs21\uc1 ";

/// Rich inline formatting span used across all built-in and custom CSL renderers.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum StyledSpan {
    Plain(String),
    Italic(String),
    Bold(String),
    Super(String),
}

impl StyledSpan {
    pub fn plain(s: impl Into<String>) -> Self {
        Self::Plain(s.into())
    }

    pub fn italic(s: impl Into<String>) -> Self {
        Self::Italic(s.into())
    }

    pub fn bold(s: impl Into<String>) -> Self {
        Self::Bold(s.into())
    }

    pub fn super_text(s: impl Into<String>) -> Self {
        Self::Super(s.into())
    }

    pub fn as_str(&self) -> &str {
        match self {
            Self::Plain(s) | Self::Italic(s) | Self::Bold(s) | Self::Super(s) => s.as_str(),
        }
    }

    pub fn is_empty(&self) -> bool {
        self.as_str().is_empty()
    }
}

/// Escapes arbitrary UTF-8 text into valid RTF 1.9 Unicode sequences.
///
/// - Escapes `\`, `{`, and `}` as `\\`, `\{`, and `\}`.
/// - Converts newlines to `\line ` and tabs to `\tab `.
/// - Encodes every non-ASCII Unicode scalar value via UTF-16 code units using
///   signed 16-bit integers (`unit as i16`), properly handling both BMP values
///   above `32767` (negative signed 16-bit values) and supplementary surrogate pairs.
pub fn escape_rtf_unicode(s: &str) -> String {
    let mut out = String::with_capacity(s.len() + 16);
    let mut utf16_buf = [0u16; 2];

    for ch in s.chars() {
        match ch {
            '\\' => out.push_str(r"\\"),
            '{' => out.push_str(r"\{"),
            '}' => out.push_str(r"\}"),
            '\r' => {}
            '\n' => out.push_str(r"\line "),
            '\t' => out.push_str(r"\tab "),
            c if (' '..='~').contains(&c) => out.push(c),
            c if c.is_ascii() => {
                // Skip other ASCII control characters to prevent corrupt RTF streams.
            }
            c => {
                let units = c.encode_utf16(&mut utf16_buf);
                for &unit in &*units {
                    let signed = unit as i16;
                    let _ = write!(out, r"\u{signed}?");
                }
            }
        }
    }

    out
}

/// Escapes HTML special characters (`&`, `<`, `>`, `"`, `'`) to prevent XSS and markup breakage.
pub fn escape_html(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for ch in s.chars() {
        match ch {
            '&' => out.push_str("&amp;"),
            '<' => out.push_str("&lt;"),
            '>' => out.push_str("&gt;"),
            '"' => out.push_str("&quot;"),
            '\'' => out.push_str("&#39;"),
            other => out.push(other),
        }
    }
    out
}

/// Renders a single list of inline [`StyledSpan`]s into the target [`OutputFormat`].
pub fn render_spans(spans: &[StyledSpan], format: OutputFormat) -> String {
    match format {
        OutputFormat::Plain => render_spans_plain(spans),
        OutputFormat::Markdown => render_spans_markdown(spans),
        OutputFormat::Html => render_spans_html(spans),
        OutputFormat::Rtf => {
            let mut out = String::from(RTF_HEADER);
            out.push_str(&render_spans_rtf_body(spans));
            out.push('}');
            out
        }
    }
}

/// Renders a bibliography (slice of formatted entries) into the target [`OutputFormat`].
///
/// When `hanging_indent` is `true`, HTML wraps entries in
/// `<div class="csl-entry" style="padding-left:2em;text-indent:-2em;">` and RTF applies
/// hanging-indent paragraph metrics (`\pard\li420\fi-420\sa120`).
pub fn render_bibliography(
    entries: &[Vec<StyledSpan>],
    format: OutputFormat,
    hanging_indent: bool,
) -> String {
    if entries.is_empty() {
        return match format {
            OutputFormat::Html => "<div class=\"csl-bib-body\"></div>".to_string(),
            OutputFormat::Rtf => format!("{RTF_HEADER}}}"),
            OutputFormat::Plain | OutputFormat::Markdown => String::new(),
        };
    }

    match format {
        OutputFormat::Plain => entries
            .iter()
            .map(|entry| render_spans_plain(entry))
            .collect::<Vec<_>>()
            .join("\n"),
        OutputFormat::Markdown => entries
            .iter()
            .map(|entry| render_spans_markdown(entry))
            .collect::<Vec<_>>()
            .join("\n\n"),
        OutputFormat::Html => {
            let mut out = String::from("<div class=\"csl-bib-body\">");
            for entry in entries {
                if hanging_indent {
                    out.push_str(
                        "<div class=\"csl-entry\" style=\"padding-left:2em;text-indent:-2em;\">",
                    );
                } else {
                    out.push_str("<div class=\"csl-entry\">");
                }
                out.push_str(&render_spans_html(entry));
                out.push_str("</div>");
            }
            out.push_str("</div>");
            out
        }
        OutputFormat::Rtf => {
            let mut out = String::from(RTF_HEADER);
            let para_prefix = if hanging_indent {
                r"\pard\li420\fi-420\sa120 "
            } else {
                r"\pard\sa120 "
            };
            for (idx, entry) in entries.iter().enumerate() {
                if idx > 0 {
                    out.push_str(r"\par ");
                }
                out.push_str(para_prefix);
                out.push_str(&render_spans_rtf_body(entry));
            }
            out.push('}');
            out
        }
    }
}

fn render_spans_plain(spans: &[StyledSpan]) -> String {
    let mut out = String::new();
    for span in spans {
        out.push_str(span.as_str());
    }
    out
}

fn render_spans_markdown(spans: &[StyledSpan]) -> String {
    let mut out = String::new();
    for span in spans {
        if span.is_empty() {
            continue;
        }
        match span {
            StyledSpan::Plain(s) => out.push_str(s),
            StyledSpan::Italic(s) => {
                out.push('*');
                out.push_str(s);
                out.push('*');
            }
            StyledSpan::Bold(s) => {
                out.push_str("**");
                out.push_str(s);
                out.push_str("**");
            }
            StyledSpan::Super(s) => {
                out.push_str("<sup>");
                out.push_str(s);
                out.push_str("</sup>");
            }
        }
    }
    out
}

fn render_spans_html(spans: &[StyledSpan]) -> String {
    let mut out = String::new();
    for span in spans {
        if span.is_empty() {
            continue;
        }
        match span {
            StyledSpan::Plain(s) => out.push_str(&escape_html(s)),
            StyledSpan::Italic(s) => {
                out.push_str("<i>");
                out.push_str(&escape_html(s));
                out.push_str("</i>");
            }
            StyledSpan::Bold(s) => {
                out.push_str("<b>");
                out.push_str(&escape_html(s));
                out.push_str("</b>");
            }
            StyledSpan::Super(s) => {
                out.push_str("<sup>");
                out.push_str(&escape_html(s));
                out.push_str("</sup>");
            }
        }
    }
    out
}

fn render_spans_rtf_body(spans: &[StyledSpan]) -> String {
    let mut out = String::new();
    for span in spans {
        if span.is_empty() {
            continue;
        }
        match span {
            StyledSpan::Plain(s) => out.push_str(&escape_rtf_unicode(s)),
            StyledSpan::Italic(s) => {
                out.push_str(r"{\i ");
                out.push_str(&escape_rtf_unicode(s));
                out.push('}');
            }
            StyledSpan::Bold(s) => {
                out.push_str(r"{\b ");
                out.push_str(&escape_rtf_unicode(s));
                out.push('}');
            }
            StyledSpan::Super(s) => {
                out.push_str(r"{\super ");
                out.push_str(&escape_rtf_unicode(s));
                out.push('}');
            }
        }
    }
    out
}

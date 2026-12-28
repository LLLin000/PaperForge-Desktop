//! Unified PaperForge Desktop SDK hub composing native Rust adapters
//! (`library`, `cite`, `ingest`, `zotero`, `pdf`) alongside `paperforge-sdk` external
//! adapters (`ocr`, `trans`, `fetch`, `embed`) under one Protocol 0.1.0 client.

use crate::pdf::PdfAdapter;
use crate::zotero::ZoteroAdapter;
use paperforge_citefmt::{export_bibtex, CiteAdapter, StyleRegistry};
use paperforge_ingest::{IngestAdapter, Resolver, ResolverConfig};
use paperforge_library::{LibraryAdapter, LibraryStore};
use paperforge_sdk::{
    ClientConfig, PaperForgeClient, RunOptions, RunResult, ToolCapability, ToolRequest,
};
use std::collections::BTreeMap;
use std::error::Error;
use std::path::Path;
use std::sync::Arc;

/// Unified in-process SDK hub backing both the `paperforge-core` CLI and the
/// persistent `serve --stdio` NDJSON daemon.
pub struct CoreHub {
    #[allow(dead_code)]
    store: Arc<LibraryStore>,
    #[allow(dead_code)]
    registry: Arc<StyleRegistry>,
    client: PaperForgeClient,
}

impl CoreHub {
    /// Opens the Native Library SQLite store at `vault_dir` and initializes all
    /// 9 Protocol 0.1.0 adapters with default network resolver settings.
    pub fn open(vault_dir: &Path) -> Result<Self, Box<dyn Error>> {
        let mut cfg = ResolverConfig::default();
        if let Ok(key) = std::env::var("PAPERFORGE_EASYSCHOLAR_KEY")
            .or_else(|_| std::env::var("EASYSCHOLAR_SECRET_KEY"))
        {
            let trimmed = key.trim();
            if !trimmed.is_empty() {
                cfg.easyscholar_secret_key = trimmed.to_string();
            }
        }
        if let Ok(email) = std::env::var("PAPERFORGE_UNPAYWALL_EMAIL") {
            let trimmed = email.trim();
            if !trimmed.is_empty() {
                cfg.unpaywall_email = trimmed.to_string();
            }
        }
        Self::open_with_resolver(vault_dir, Resolver::new(cfg))
    }

    /// Opens the Native Library SQLite store at `vault_dir` using an explicit
    /// [`Resolver`] (enabling deterministic, 100% offline tests).
    pub fn open_with_resolver(
        vault_dir: &Path,
        resolver: Resolver,
    ) -> Result<Self, Box<dyn Error>> {
        let store = Arc::new(LibraryStore::open(vault_dir)?);
        // Wire full paperforge-citefmt BibTeX exporter into LibraryStore auto-sync targets.
        store.set_bib_formatter(Arc::new(export_bibtex));

        let registry = Arc::new(StyleRegistry::new());
        let resolver = Arc::new(resolver);

        let config = ClientConfig::new()
            .with_adapter(Arc::new(LibraryAdapter::new(Arc::clone(&store))))
            .with_adapter(Arc::new(CiteAdapter::new(
                Arc::clone(&store),
                Arc::clone(&registry),
            )))
            .with_adapter(Arc::new(IngestAdapter::with_store_and_resolver(
                Arc::clone(&store),
                resolver,
            )))
            .with_adapter(Arc::new(ZoteroAdapter::new(Arc::clone(&store))))
            .with_adapter(Arc::new(PdfAdapter::new()));

        let client = PaperForgeClient::with_config(config);

        Ok(Self {
            store,
            registry,
            client,
        })
    }

    /// Returns capability descriptors for all registered adapters (`cite`, `embed`,
    /// `fetch`, `ingest`, `library`, `ocr`, `pdf`, `trans`, `zotero`).
    pub fn capabilities(&self) -> BTreeMap<String, ToolCapability> {
        self.client.capabilities()
    }

    /// Executes a single PaperForge Protocol 0.1.0 request through the unified client.
    pub fn run(&self, req: &ToolRequest, opts: RunOptions<'_>) -> RunResult {
        self.client.run(req, opts)
    }

    /// Accesses the shared Native Library store.
    #[cfg(test)]
    pub fn store(&self) -> &Arc<LibraryStore> {
        &self.store
    }

    /// Accesses the shared citation style registry.
    #[cfg(test)]
    pub fn registry(&self) -> &Arc<StyleRegistry> {
        &self.registry
    }
}

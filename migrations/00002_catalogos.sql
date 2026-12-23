-- GENERADO por `task catalogos:sync` (internal/catalogos) desde catalogos/, copia de
-- contratos/catalogos. No editar a mano. Una versión nueva de un catálogo va en una migración
-- NUEVA (nunca se reescribe esta, ya aplicada).
--   sunat-06: Superintendencia Nacional de Aduanas y de Administración Tributaria (SUNAT) — Anexo 8 consolidado, hoja Catálogos de AjustesValidacionesCPEv20261125.xlsx (2026-11-25)

-- +goose Up

-- sunat-06/tipos-documento-identidad.csv: 13 filas, sha256 e4fc40235eb3a56d54c3c443852f34b6911b0b78a90b19752737d3a2c3ab5b0b
INSERT INTO tipos_documento_identidad (codigo, abreviatura, descripcion, longitud_min, longitud_max, solo_digitos) VALUES
  ('0', 'DOC.TRIB.NO.DOM', 'DOC.TRIB.NO.DOM.SIN.RUC', NULL, NULL, false),
  ('1', 'DNI', 'Documento Nacional de Identidad', 8, 8, true),
  ('4', 'CARNET EXT.', 'Carnet de extranjería', NULL, 12, false),
  ('6', 'RUC', 'Registro Unico de Contributentes', 11, 11, true),
  ('7', 'PASAPORTE', 'Pasaporte', NULL, 12, false),
  ('A', 'CED. DIPLOMÁTICA', 'Cédula Diplomática de identidad', NULL, NULL, false),
  ('B', 'DOC.IDENT.PAÍS RES.', 'DOC.IDENT.PAIS.RESIDENCIA-NO.D', NULL, NULL, false),
  ('C', 'TIN', 'Tax Identification Number - TIN – Doc Trib PP.NN', NULL, NULL, false),
  ('D', 'IN', 'Identification Number - IN – Doc Trib PP. JJ', NULL, NULL, false),
  ('E', 'TAM', 'TAM- Tarjeta Andina de Migración', NULL, NULL, false),
  ('F', 'PTP', 'Permiso Temporal de Permanencia - PTP', NULL, NULL, false),
  ('G', 'SALVOCONDUCTO', 'Salvoconducto', NULL, NULL, false),
  ('H', 'CPP', 'Carné Permiso Temp.Perman. - CPP', NULL, NULL, false);

-- +goose Down
DELETE FROM tipos_documento_identidad;

#pragma once

// Мета-грамматика: как выглядят @contract, @semantics, @replace.
// Движок знает только это. Всё остальное — данные.
const char *KeyGrammar = "@grammar";

const char *META_GRAMMAR = R"(
  File        <- _ Directive* _ Grammar

  Directive   <- (Contract / Semantics / Replace) _

  Contract    <- "@contract" _ KeyValue* "@end"
  Semantics   <- "@semantics" _ SemKeyValue* "@end"
  Replace     <- "@replace" _ Ident
  Grammar     <- "@grammar"

  KeyValue    <- Ident _ ":" _ Ident _ ";"? _
  SemKeyValue <- Ident _ ":" _ IdentList _ ";"? _
  IdentList   <- Ident ("," _ Ident)*

  Ident       <- [a-zA-Z_][a-zA-Z0-9_]*

  _           <- (WhiteSpace / Comment)*
  WhiteSpace  <- [ \t\r\n]
  Comment     <- "#" [^\n]*
)";
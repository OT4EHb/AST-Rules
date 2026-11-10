#pragma once
const char *KeyGrammar = "@grammar";

const char *META_GRAMMAR_LANG = R"(
  File        <- _ Contract _ Semantics _ "@grammar" _

  Contract    <- "@contract" _ KeyValue* "@end"
  Semantics   <- "@semantics" _ SemKeyValue* "@end"

  KeyValue    <- Ident _ ":" _ Ident _ ";"? _
  SemKeyValue <- Ident _ ":" _ IdentList _ ";"? _
  IdentList   <- Ident ("," _ Ident)*

  Ident       <- < [a-zA-Z_][a-zA-Z0-9_]* >
  ~_           <- [ \t\r\n]*
)";

const char *META_GRAMMAR_EXT = R"(
  File        <- _ Entry _ "@grammar" _
  Entry     <- "@entry" _ Ident _
  Ident       <- < [a-zA-Z_][a-zA-Z0-9_]* >
  ~_           <- [ \t\r\n]*
)";
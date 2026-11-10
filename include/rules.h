#pragma once
#include <string>
#include <vector>
#include <algorithm>
#include <stdexcept>
#include "parser.hpp"

struct Rule {
    std::string name;
    std::string phase;
    int priority = 0;
    std::string match_kind;     // "node" или "resolved_type"
    std::string match_value;
    std::string action;         // "replace" или "generate"
    std::string action_text;
};

const char *RULES_GRAMMAR = R"(
  Rules       <- _ Rule* _
  Rule        <- "rule" _ Ident _ "{" _ RuleBody _ "}" _
  RuleBody    <- (Phase / Priority / Match / Replace / Generate)*
  Phase       <- "phase" _ ":" _ Ident _ ";"? _
  Priority    <- "priority" _ ":" _ Number _ ";"? _
  Match       <- "match" _ ":" _ "{" _ MatchBody _ "}" _
  MatchBody   <- (NodeMatch / ResolvedMatch)*
  NodeMatch   <- "node" _ ":" _ < Ident > _ ";"? _
  ResolvedMatch <- "resolved_as" _ ":" _ < Ident >_ ";"? _
  Replace     <- "replace" _ ":" _ ReplaceBody _
  ReplaceBody <- < [^\n]+ > _
  Generate    <- "generate" _ ":" _ GenerateBody _
  GenerateBody<- "<<<" < (!">>>" .)* > ">>>" _
  Ident       <- < [a-zA-Z_][a-zA-Z0-9_]* >
  Number      <- < [0-9]+ >
  _           <- [ \t\r\n]*
)";

std::vector<Rule> parse_rules(const std::string &text) {
    Parser parser(RULES_GRAMMAR);

    std::shared_ptr<peg::Ast> ast;
    if (!parser->parse(text.c_str(), ast)) {
        throw std::runtime_error("Failed to parse rules.meta");
    }

    std::vector<Rule> rules;
    for (auto &node : ast->nodes) {
        if (node->name != "Rule") continue;
        Rule r;
        for (auto &body : node->nodes) {
            if (body->name == "Ident") r.name = body->token;
            else if (body->name == "RuleBody") {
                for (auto &child : body->nodes) {
                    if (child->name == "Phase")    r.phase = child->token;
                    else if (child->name == "Priority") std::from_chars(
                        child->token.data(), child->token.data() + child->token.size(), r.priority
                    );
                    else if (child->name == "Match") {
                        for (auto &m : child->nodes[3]->nodes) {
                            if (m->name == "NodeMatch") { 
                                r.match_kind = "node"; 
                                r.match_value = m->token; 
                            }
                            if (m->name == "ResolvedMatch") {
                                r.match_kind = "resolved";
                                r.match_value = m->token; 
                            }
                        }
                    }
                    else if (child->name == "Replace") {
                        r.action = "replace"; r.action_text = child->nodes[2]->token; 
                    }
                    else if (child->name == "Generate") { 
                        r.action = "generate"; r.action_text = child->nodes[2]->token;
                    }
                }
            }
        }
        rules.push_back(r);
    }

    std::sort(rules.begin(), rules.end(),
              [](const Rule &a, const Rule &b) { return a.priority < b.priority; });
    return rules;
}
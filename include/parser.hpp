#pragma once
#include <peglib.h>

class Parser {
	peg::parser parser;
public:
	Parser(std::string_view text) {
        parser.set_error_reporter([](const peg::ErrorReport &r) {
            std::cerr << r.line << ":" << r.col << ": ";
            if (!r.message.empty()) {
                std::cerr << r.message;
            }
            else {
                std::cerr << "syntax error, unexpected '" << r.unexpected_token << "'";
                if (!r.expected_literals.empty()) {
                    std::cerr << "\nexpecting literals: " << "`" << r.expected_literals[0] << "`";
                    for (size_t i = 1; i < r.expected_literals.size(); ++i) {
                        std::cerr << " or " << "`" << r.expected_literals[i] << "`";
                    }
                }
                if (!r.expected_rules.empty()) {
                    std::cerr << "\nexpecting rules: " << "`" << r.expected_rules[0] << "`";
                    for (size_t i = 1; i < r.expected_rules.size(); ++i) {
                        std::cerr << " or " << "`" << r.expected_rules[i] << "`";
                    }
                }
            }
            std::cerr << "\n";
        });
        /*parser.set_logger([](size_t line, size_t col, const std::string &msg, const std::string &rule) {
            std::cerr << "Ошибка парсинга на " << line << ":" << col
                << " - " << msg << " Rule: " << rule << "\n";
        });*/
        parser.load_grammar(text);
        parser.enable_ast();
	}
    peg::parser* operator->() {
        return &parser;
    }
};
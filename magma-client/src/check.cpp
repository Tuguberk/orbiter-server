// check.cpp - an allow-list for Magma programs.
//
// Magma can run shell commands, open any file and evaluate strings. So the
// check does not look for dangerous things. It splits the program into tokens
// and refuses every token that is not in the tables below.

#include "check.h"

#include <set>

namespace magma_client {

// ---------------------------------------------------------------------------
// The allow-list. It covers the functions of Orbiter that end in
// run_magma_file, see layer3_group_actions/interfaces/magma_interface.cpp.
// When Orbiter gets a new call, add its names here.
//
// Never add anything that reaches files, other programs or the evaluator:
// System, Pipe, POpen, Open, Read, Write, PrintFile, load, iload, eval, ...
// ---------------------------------------------------------------------------

static const std::set<std::string> allowed_names = {
	// keywords
	"do", "end", "eq", "false", "for", "ge", "if", "in", "mod", "printf",
	"sub", "then", "to", "true",

	// intrinsics
	"Centralizer", "ConjugacyClasses", "Degree", "ElementaryAbelianSubgroups",
	"FewGenerators", "Generators", "Inverse", "Normalizer", "NumberingMap",
	"Order", "PermutationGroup", "SubgroupClasses", "Sym",

	// parameters and record fields
	"OrderEqual", "length", "order", "subgroup",

	// variables ("id" is how Orbiter prints the identity permutation)
	"C", "G", "H", "Indicator", "N", "S", "Subgroups",
	"f", "g", "gens", "h", "i", "id", "j", "k",
};

// Strings are compared as they are written in the program. The last one is a
// real newline: Orbiter writes it between the quotes in two of its programs.
static const std::set<std::string> allowed_strings = {
	"%o", " ", "\\n", " \\n", "\n",
};

// There is no '/' and no '%' here, so comments and shell escapes are refused.
static const std::string allowed_symbols = "()[]<>|,;:=#^.`!-";

// SetOutputFile("<file name>"); and UnsetOutputFile(); are not in the tables.
// Each must appear exactly once, in this order and exactly in this form.

// ---------------------------------------------------------------------------

static bool is_letter(char c)
{
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_';
}
static bool is_digit(char c) { return c >= '0' && c <= '9'; }
static bool is_letter_or_digit(char c) { return is_letter(c) || is_digit(c); }
static bool is_space(char c) { return c == ' ' || c == '\t' || c == '\n'; }

struct Token {
	enum Kind { end, name, number, string, symbol };
	Kind kind;
	std::string text; // as in the program, a string without its quotes
	int line;
};

[[noreturn]] static void refuse(const Token &token, const std::string &reason)
{
	std::string text; // short and printable
	for (char c : token.text.substr(0, 40)) {
		text += (c >= ' ' && c <= '~') ? c : '?';
	}
	throw CheckError("line " + std::to_string(token.line) + ": '" + text
			+ "' " + reason);
}

class Tokenizer {
public:
	explicit Tokenizer(const std::string &code) : code(code) {}

	Token next()
	{
		take_while(is_space);
		if (pos == code.size()) {
			return { Token::end, "", line };
		}
		const char c = code[pos];
		if (is_letter(c)) {
			return { Token::name, take_while(is_letter_or_digit), line };
		}
		if (is_digit(c)) {
			return { Token::number, take_while(is_digit), line };
		}
		if (c == '"') {
			return take_string();
		}
		pos++;
		return { Token::symbol, std::string(1, c), line };
	}

private:
	const std::string &code;
	std::size_t pos = 0;
	int line = 1;

	std::string take_while(bool (*belongs)(char))
	{
		const std::size_t start = pos;
		for (; pos < code.size() && belongs(code[pos]); pos++) {
			line += code[pos] == '\n';
		}
		return code.substr(start, pos - start);
	}

	Token take_string()
	{
		Token token = { Token::string, "", line };
		for (pos++; pos < code.size() && code[pos] != '"'; pos++) {
			if (code[pos] == '\\' && pos + 1 < code.size()) {
				token.text += code[pos++]; // the next character is escaped
			}
			token.text += code[pos];
			line += code[pos] == '\n';
		}
		if (pos == code.size()) {
			refuse(token, "is a string without an end");
		}
		pos++;
		return token;
	}
};

static void expect(Tokenizer &tokens, const std::string &symbols)
{
	for (char symbol : symbols) {
		const Token t = tokens.next();
		if (t.kind != Token::symbol || t.text[0] != symbol) {
			refuse(t, std::string("stands where '") + symbol + "' must be");
		}
	}
}

// Letters, digits, '_', '-' and '.', but no dot at the start.
static bool is_plain_file_name(const std::string &name)
{
	for (char c : name) {
		if (!is_letter_or_digit(c) && c != '-' && c != '.') {
			return false;
		}
	}
	return !name.empty() && name.size() <= 200 && name[0] != '.'
			&& name != program_file_name;
}

std::string check_magma_code(const std::string &code)
{
	if (code.size() > max_code_size) {
		throw CheckError("the program is larger than 8 MiB");
	}
	Tokenizer tokens(code);
	std::string output_file;
	bool is_closed = false;

	for (Token t = tokens.next(); t.kind != Token::end; t = tokens.next()) {
		if (t.kind == Token::name && t.text == "SetOutputFile") {
			if (!output_file.empty()) {
				refuse(t, "appears more than once");
			}
			expect(tokens, "(");
			const Token file = tokens.next();
			if (file.kind != Token::string || !is_plain_file_name(file.text)) {
				refuse(file, "is not a plain file name");
			}
			output_file = file.text;
			expect(tokens, ");");
		}
		else if (t.kind == Token::name && t.text == "UnsetOutputFile") {
			if (output_file.empty() || is_closed) {
				refuse(t, "must appear once, after SetOutputFile");
			}
			is_closed = true;
			expect(tokens, "();");
		}
		else if ((t.kind == Token::name && !allowed_names.count(t.text))
				|| (t.kind == Token::string && !allowed_strings.count(t.text))
				|| (t.kind == Token::symbol
					&& allowed_symbols.find(t.text) == std::string::npos)) {
			refuse(t, "is not allowed");
		}
	}
	if (!is_closed) {
		throw CheckError("SetOutputFile or UnsetOutputFile is missing");
	}
	return output_file;
}

}

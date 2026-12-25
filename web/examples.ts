// The examples of the submission guide and of the help in Sessions.
// Every command here was run with the pinned Orbiter version.
export type ExampleFile = { name: string; text: string };
export type Example = {
  group: string;
  name: string; // short, for lists
  title: string; // also the subject of the e-mail
  description: string;
  command: string;
  result: string;
  file?: ExampleFile; // to attach to the e-mail or to upload to the session
};

const makefile: ExampleFile = {
  // Not "makefile": a second download would become "makefile (1)", which is
  // not recognised, while "example (1).mk" is.
  name: "example.mk",
  text: `# Example makefile for the Orbiter portal
Q=5
PRIMES="2,3,5,7,11,13"

primes:
	$(ORBITER) -v 2 -define S -set -here $(PRIMES) -end -print_symbols

field_report:
	$(ORBITER) -v 3 \\
		-define F -finite_field -q $(Q) -end \\
		-with F -do -finite_field_activity -cheat_sheet_GF -end

hamming:
	$(ORBITER) -v 2 \\
		-define G -graph -Hamming 3 2 -end \\
		-with G -do -graph_theoretic_activity -export_csv -end

hamming_column: hamming
	$(ORBITER) -v 2 -csv_file_select_cols Hamming_3_2.csv _one C0
`,
};

export const examples: Example[] = [
  {
    group: "Basics",
    name: "Set of primes",
    title: "Set of primes",
    description:
      "Defines a set and prints the symbol table. A good first test.",
    command:
      'orbiter -v 2 -define S -set -here "2,3,5,7,11,13" -end\n  -print_symbols',
    result: "The terminal output",
  },
  {
    group: "Basics",
    name: "Report as PDF",
    title: "GF(5) report",
    description:
      "Writes a report about the field with 5 elements. The TeX file is compiled for you.",
    command:
      "orbiter -v 3 -define F -finite_field -q 5 -end\n  -with F -do -finite_field_activity -cheat_sheet_GF -end",
    result: "GF_5.pdf and its TeX source",
  },
  {
    group: "Basics",
    name: "Tables as CSV",
    title: "GF(5) tables",
    description: "Exports the operation tables of the field with 5 elements.",
    command:
      "orbiter -v 3 -define F -finite_field -q 5 -end\n  -with F -do -finite_field_activity -export_tables -end",
    result: "CSV files, for example for a spreadsheet",
  },
  {
    group: "Basics",
    name: "Group report",
    title: "PGL(3,2) report",
    description:
      "Creates a projective linear group and writes a report about it.",
    command:
      "orbiter -v 3 -define G -linear_group -PGL 3 2 -end\n  -define Draw -draw_options -radius 200 -line_width 0.5 -end\n  -with G -do -group_theoretic_activity -report Draw -end",
    result: "A PDF and its TeX source",
  },
  {
    group: "Steps and files",
    name: "Two steps",
    title: "Hamming graph, two steps",
    description:
      "Step 1 writes Hamming_3_2.csv. Step 2 reads that file and keeps column C0.",
    command:
      "orbiter -v 2 -define G -graph -Hamming 3 2 -end\n  -with G -do -graph_theoretic_activity -export_csv -end\norbiter -v 2 -csv_file_select_cols Hamming_3_2.csv _one C0",
    result: "Hamming_3_2.csv and Hamming_3_2_one.csv",
  },
  {
    group: "Steps and files",
    name: "Your own CSV file",
    title: "Select a CSV column",
    description:
      "Reads a file that you send along and keeps column B. Quotation marks are needed because the name has a space.",
    command: 'orbiter -v 2 -csv_file_select_cols "data file.csv" _selected B',
    result: "data file_selected.csv",
    file: {
      name: "data file.csv",
      text: "Row,A,B\n0,1,2\n1,3,4\n2,5,6\nEND\n",
    },
  },
  {
    group: "Labels",
    name: "Name a list",
    title: "Set from a label",
    description:
      "PRIMES stands for the list. Define it once and use it as $(PRIMES) as often as you like.",
    command:
      'PRIMES="2,3,5,7,11,13"\norbiter -v 2 -define S -set -here $(PRIMES) -end\n  -print_symbols',
    result: "The terminal output",
  },
  {
    group: "Labels",
    name: "Labels in labels",
    title: "GF(7) report from labels",
    description:
      "FIELD uses Q, and the command uses FIELD. To get another field, change only the number in the first line.",
    command:
      "Q=7   # the order of the field\nFIELD=-finite_field -q $(Q) -end\n\norbiter -v 3 -define F $(FIELD)\n  -with F -do -finite_field_activity -cheat_sheet_GF -end",
    result: "GF_7.pdf and its TeX source",
  },
  {
    group: "Makefiles",
    name: "Run a target",
    title: "Makefile: field report",
    description: "Runs the target field_report of the makefile.",
    command: "MAKE field_report",
    result: "GF_5.pdf and its TeX source",
    file: makefile,
  },
  {
    group: "Makefiles",
    name: "Several targets",
    title: "Makefile: several targets",
    description:
      "Runs two targets in order. hamming_column needs hamming, so hamming runs first by itself.",
    command: "MAKE primes hamming_column",
    result: "Hamming_3_2.csv and Hamming_3_2_one.csv",
    file: makefile,
  },
  {
    group: "Makefiles",
    name: "Change a value",
    title: "Makefile: another field",
    description:
      "The makefile says Q=5. A label in your message replaces it for this job. The file stays as it is.",
    command: "Q=7\nMAKE field_report",
    result: "GF_7.pdf and its TeX source",
    file: makefile,
  },
  {
    group: "Makefiles",
    name: "Paste a makefile",
    title: "Makefile inside the message",
    description:
      "No attachment: the target is part of the message, and the MAKE line says what to run.",
    command:
      'PRIMES="2,3,5,7,11,13"\n\nprimes:\n\t$(ORBITER) -v 2 \\\n\t\t-define S -set -here $(PRIMES) -end \\\n\t\t-print_symbols\n\nMAKE primes',
    result: "The terminal output",
  },
  {
    group: "Magma",
    name: "Conjugacy classes",
    title: "Conjugacy classes of PGL(2,5)",
    description:
      "Orbiter lets Magma compute the classes. This works only while a computer with Magma is connected to the portal.",
    command:
      "orbiter -v 3 -define G -linear_group -PGL 2 5 -end\n  -define Orb -orbits -group G -conjugacy_classes_by_magma -end\n  -with G -do -group_theoretic_activity -diagram Orb -end",
    result: "PDF reports and CSV files about the classes",
  },
];

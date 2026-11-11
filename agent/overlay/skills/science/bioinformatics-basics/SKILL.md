---
name: bioinformatics-basics
description: "Handle common bioinformatics tasks with Biopython and CLI tools: sequences, FASTA/FASTQ, BLAST, alignments, databases, reproducible pipelines."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [bioinformatics, biopython, fasta, blast, ncbi, ensembl, sequences]
    related_skills: [biology-literature-review, data-analysis-python]
---

# Bioinformatics basics

Research and education use. Do not handle identifiable human genomic or patient data without the user confirming it is permitted and stays on this server.

## Setup (user-level)
```bash
uv venv ~/synus/envs/bio && source ~/synus/envs/bio/bin/activate
uv pip install biopython pandas matplotlib pysam
# CLI tools via conda/mamba if the user has it: samtools, bcftools, blast, mafft, fastqc, seqkit
command -v micromamba mamba conda seqkit samtools blastn mafft
```
Without root, prefer `micromamba create -n bio -c conda-forge -c bioconda samtools blast mafft seqkit fastqc`.

## Sequences with Biopython
```python
from Bio import SeqIO
from Bio.Seq import Seq
from Bio.SeqUtils import gc_fraction
recs = list(SeqIO.parse("in.fasta", "fasta"))
for r in recs: print(r.id, len(r), round(gc_fraction(r.seq), 3))
s = Seq("ATGGCCATTGTAATGGGCCGCTGA"); s.reverse_complement(); s.translate(to_stop=True)
```
FASTQ stats: `seqkit stats reads.fastq.gz`; quality: `fastqc reads.fastq.gz -o qc/`.

## Fetch from databases (NCBI E-utilities, Ensembl REST, UniProt REST)
```bash
curl -s "https://eutils.ncbi.nlm.nih.gov/entrez/eutils/efetch.fcgi?db=nuccore&id=NM_000546&rettype=fasta&retmode=text" > tp53.fa
curl -s "https://rest.uniprot.org/uniprotkb/P04637.fasta"
curl -s -H "Content-Type: application/json" "https://rest.ensembl.org/lookup/symbol/homo_sapiens/BRCA1?expand=0"
```
Rate limits: NCBI 3 req/s without a key; Ensembl 15 req/s. Record accession + version + fetch date.

## Common tasks
- **BLAST**: remote `blastn -query q.fa -db nt -remote -outfmt 6 -max_target_seqs 10` (slow, polite), or local `makeblastdb -in db.fa -dbtype nucl` then `blastn`. Report E-value, identity, coverage, not just "top hit".
- **Alignment**: `mafft --auto in.fa > aln.fa`; view conservation with Biopython `AlignIO`. Trees: `iqtree2 -s aln.fa -m MFP -B 1000` if installed.
- **Mapping/variants**: `bwa mem`/`minimap2` -> `samtools sort/index` -> `bcftools mpileup | bcftools call`; always record reference build (GRCh38 vs 37) and tool versions.
- **Primer/motif/ORF finding**: Biopython + regex; validate on a known example first.

## Quality bar
Pipeline as a script or Snakemake/Makefile with versions logged; seeds fixed; input checksums recorded; sanity-check outputs (read counts, mapping rate, expected sequence length); keep intermediate files out of outputs; large downloads run in the background with logs; state clearly which results are computed here versus taken from databases.

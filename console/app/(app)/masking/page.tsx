"use client";

import { scanStatus } from "@/lib/masking";
import { Suspense } from "react";
import { WithRepository } from "@/components/RepositoryPicker";
import { bytes } from "@/lib/format";
import { query, useApi } from "@/lib/api";
import {
  Badge,
  Card,
  Empty,
  Loaded,
  Page,
  Row,
  Table,
  TableSkeleton,
  TableWrap,
  Td,
  Th,
  When,
} from "@/components/ui";

interface Rule {
  table_name: string;
  column_name: string;
  transform: string;
  link: string | null;
  reason: string | null;
  confirmed: boolean;
}

interface Attestation {
  version: string;
  verified: boolean;
  attestation: {
    report?: { tables?: number; columns?: number; masked?: number; rows_sampled?: number };
    scanner?: string;
  } | null;
  created_at: string;
  size_bytes: string | number | null;
}

function Masking({ repository }: { repository: string }) {
  const rules = useApi<Rule[]>(() => query("masking.rules", { repository }), [repository]);
  const goldens = useApi<Attestation[]>(
    () => query("masking.attestations", { repository }),
    [repository],
  );

  return (
    <div className="space-y-6">
      <Card
        title="Rules"
        note="What is replaced when your data is copied. A suggested rule came from a scan, and nobody has approved it yet."
      >
        <Loaded state={rules} skeleton={<TableSkeleton rows={5} cols={4} />}>
          {(rows) =>
            rows.length === 0 ? (
              <Empty title="No masking rules">
                A scan of this repository's database suggests the first rules. It has not run yet.
              </Empty>
            ) : (
              <TableWrap>
                <Table>
                  <thead>
                    <tr>
                      <Th>Table</Th>
                      <Th>Column</Th>
                      <Th>Transform</Th>
                      <Th>Link</Th>
                      <Th>Reason</Th>
                      <Th>State</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((r) => (
                      <Row key={`${r.table_name}.${r.column_name}`}>
                        <Td mono>{r.table_name}</Td>
                        <Td label="Column" mono>{r.column_name}</Td>
                        <Td label="Transform">{r.transform}</Td>
                        <Td label="Link" mono>{r.link ?? "--"}</Td>
                        <Td label="Reason" className="max-w-[34ch]">{r.reason ?? "--"}</Td>
                        <Td label="State">
                          <Badge tone={r.confirmed ? "pass" : "warn"}>
                            {r.confirmed ? "approved" : "suggested"}
                          </Badge>
                        </Td>
                      </Row>
                    ))}
                  </tbody>
                </Table>
              </TableWrap>
            )
          }
        </Loaded>
      </Card>

      <Card
        title="Database copies"
        note="Passed means the scan found no personal data in the sample. Tests can also use an empty copy. Approved means the sample size was not reported."
      >
        <Loaded state={goldens} skeleton={<TableSkeleton rows={4} cols={5} />}>
          {(rows) =>
            rows.length === 0 ? (
              <Empty title="No database copies yet">
                Copies of your database appear here with the result of their scan. The af golden refresh command makes one.
              </Empty>
            ) : (
              <TableWrap>
                <Table>
                  <thead>
                    <tr>
                      <Th>Version</Th>
                      <Th>Scan</Th>
                      <Th numeric>Tables</Th>
                      <Th numeric>Columns</Th>
                      <Th numeric>Masked</Th>
                      <Th numeric>Size</Th>
                      <Th>Built</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((g) => {
                      const report = g.attestation?.report;
                      const scan = scanStatus(g.verified, report);
                      return (
                        <Row key={g.version}>
                          <Td mono>{g.version}</Td>
                          <Td label="Scan">
                            <Badge tone={scan.tone}>{scan.label}</Badge>
                          </Td>
                          <Td label="Tables" numeric>{report?.tables ?? "--"}</Td>
                          <Td label="Columns" numeric>{report?.columns ?? "--"}</Td>
                          <Td label="Masked" numeric>{report?.masked ?? "--"}</Td>
                          <Td label="Size" numeric>{bytes(g.size_bytes)}</Td>
                          <Td label="Built">
                            <When value={g.created_at} />
                          </Td>
                        </Row>
                      );
                    })}
                  </tbody>
                </Table>
              </TableWrap>
            )
          }
        </Loaded>
      </Card>
    </div>
  );
}

export default function MaskingPage() {
  return (
    <Suspense
      fallback={
        <Page title="Masking">
          <Card title="Rules">
            <TableSkeleton rows={5} cols={5} />
          </Card>
        </Page>
      }
    >
      <Page
        title="Masking"
        lede="Masking replaces sensitive values in copied data before tests use it. Review the rules, and see what the scan for personal data said about each copy."
      >
        <WithRepository>{(repository) => <Masking repository={repository} />}</WithRepository>
      </Page>
    </Suspense>
  );
}

/*
Copyright 2026 The cert-manager Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package certificaterequest

import (
	"context"
	"crypto/x509"
	"time"

	apiutil "github.com/cert-manager/cert-manager/pkg/api/util"
	cmapi "github.com/cert-manager/cert-manager/pkg/apis/certmanager/v1"
	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	"github.com/cert-manager/cert-manager/test/unit/gen"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/cert-manager/vault-issuer/test/e2e/framework"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// vaultIssuerFieldOwner is the field manager vault-issuer uses for every
// server-side apply it makes (internal/controller.FieldOwner). Its presence in
// an object's managedFields is proof that vault-issuer wrote to that object.
const vaultIssuerFieldOwner = "vault.cert-manager.io"

// cert-manager's Issuer and ClusterIssuer kinds are shared by every in-tree
// issuer type, so vault-issuer's controllers see every CertificateRequest in
// the cluster. These specs check that a request for a non-Vault issuer is left
// completely alone. Without the IgnoreCertificateRequest hook, issuer-lib
// writes a Ready=Unknown/Initializing condition to the request as soon as it
// is approved, racing cert-manager's own issuer controllers.
var _ = framework.CertManagerDescribe("CertificateRequest for a non-Vault Issuer", func() {
	runForeignIssuerTests(cmapi.IssuerKind)
})

var _ = framework.CertManagerDescribe("CertificateRequest for a non-Vault ClusterIssuer", func() {
	runForeignIssuerTests(cmapi.ClusterIssuerKind)
})

func runForeignIssuerTests(issuerKind string) {
	f := framework.NewDefaultFramework("foreign-issuer-certificaterequest")

	certificateRequestName := "test-foreign-certificaterequest"
	var issuerName string

	JustAfterEach(func(testingCtx context.Context) {
		By("Cleaning up")
		if issuerKind == cmapi.ClusterIssuerKind && issuerName != "" {
			err := f.CertManagerClientSet.CertmanagerV1().ClusterIssuers().Delete(testingCtx, issuerName, metav1.DeleteOptions{})
			Expect(err).NotTo(HaveOccurred())
		}
	})

	It("should not be touched by vault-issuer", func(testingCtx context.Context) {
		By("Creating a non-Vault " + issuerKind)
		if issuerKind == cmapi.IssuerKind {
			iss, err := f.CertManagerClientSet.CertmanagerV1().Issuers(f.Namespace.Name).Create(testingCtx,
				gen.IssuerWithRandomName("test-selfsigned-issuer-",
					gen.SetIssuerNamespace(f.Namespace.Name),
					gen.SetIssuerSelfSigned(cmapi.SelfSignedIssuer{}),
				), metav1.CreateOptions{})
			Expect(err).NotTo(HaveOccurred())
			issuerName = iss.Name
		} else {
			iss, err := f.CertManagerClientSet.CertmanagerV1().ClusterIssuers().Create(testingCtx,
				gen.ClusterIssuerWithRandomName("test-ca-clusterissuer-",
					gen.SetIssuerCASecretName("does-not-need-to-exist"),
				), metav1.CreateOptions{})
			Expect(err).NotTo(HaveOccurred())
			issuerName = iss.Name
		}

		By("Creating a CertificateRequest that references it")
		crClient := f.CertManagerClientSet.CertmanagerV1().CertificateRequests(f.Namespace.Name)
		csr, _, err := gen.CSR(x509.ECDSA, gen.SetCSRCommonName("foreign.example"))
		Expect(err).NotTo(HaveOccurred())
		_, err = crClient.Create(testingCtx, gen.CertificateRequest(certificateRequestName,
			gen.SetCertificateRequestNamespace(f.Namespace.Name),
			gen.SetCertificateRequestIssuer(cmmeta.IssuerReference{Kind: issuerKind, Name: issuerName}),
			gen.SetCertificateRequestCSR(csr),
		), metav1.CreateOptions{})
		Expect(err).NotTo(HaveOccurred())

		// issuer-lib ignores unapproved requests, so approval is the moment at
		// which vault-issuer would write to the request if it were going to.
		By("Waiting for cert-manager to approve the CertificateRequest")
		Eventually(func(g Gomega) {
			cr, err := crClient.Get(testingCtx, certificateRequestName, metav1.GetOptions{})
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(apiutil.CertificateRequestIsApproved(cr)).To(BeTrue(), "CertificateRequest not yet approved")
		}).WithContext(testingCtx).WithTimeout(time.Minute).WithPolling(500 * time.Millisecond).Should(Succeed())

		By("Verifying vault-issuer never writes to the CertificateRequest")
		Consistently(func(g Gomega) {
			cr, err := crClient.Get(testingCtx, certificateRequestName, metav1.GetOptions{})
			g.Expect(err).NotTo(HaveOccurred())

			for _, mf := range cr.ManagedFields {
				g.Expect(mf.Manager).NotTo(Equal(vaultIssuerFieldOwner),
					"vault-issuer wrote to a CertificateRequest for a non-Vault %s (operation=%s, fields=%s)",
					issuerKind, mf.Operation, mf.FieldsV1)
			}
			for _, cond := range cr.Status.Conditions {
				g.Expect(cond.Message).NotTo(ContainSubstring(vaultIssuerFieldOwner),
					"vault-issuer set condition %s=%s on a CertificateRequest for a non-Vault %s", cond.Type, cond.Status, issuerKind)
			}
		}).WithContext(testingCtx).WithTimeout(15 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())
	})
}

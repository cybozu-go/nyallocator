package controller

import (
	"context"
	"io"
	"net/http"
	"time"

	nyallocatorv1 "github.com/cybozu-go/nyallocator/api/v1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

var _ = Describe("NodeTemplate Controller", func() {
	Context("When reconciling a resource", func() {
		var stopFunc func()
		ctx := context.Background()

		BeforeEach(func() {
			mgr, err := ctrl.NewManager(cfg, ctrl.Options{
				Scheme:         scheme,
				LeaderElection: false,
				Metrics: metricsserver.Options{
					BindAddress: ":8080",
				},
				Controller: config.Controller{
					SkipNameValidation: ptr.To(true),
				},
			})
			Expect(err).NotTo(HaveOccurred())
			nodeTemplateReconciler := &NodeTemplateReconciler{
				Client:             mgr.GetClient(),
				Scheme:             scheme,
				RequeueRateLimiter: workqueue.NewTypedItemExponentialFailureRateLimiter[ctrl.Request](1*time.Second, 1*time.Second),
			}
			Expect(nodeTemplateReconciler.SetupWithManager(mgr)).To(Succeed())
			nodeReconciler := &NodeReconciler{
				Client: mgr.GetClient(),
				Scheme: scheme,
			}
			Expect(nodeReconciler.SetupWithManager(mgr)).To(Succeed())
			ctx, cancel := context.WithCancel(ctx)
			stopFunc = cancel
			go func() {
				err := mgr.Start(ctx)
				if err != nil {
					panic(err)
				}
			}()
			time.Sleep(100 * time.Millisecond)
		})

		AfterEach(func() {
			err := k8sClient.DeleteAllOf(ctx, &nyallocatorv1.NodeTemplate{})
			Expect(err).NotTo(HaveOccurred())
			Eventually(func(g Gomega) {
				ntList := &nyallocatorv1.NodeTemplateList{}
				err := k8sClient.List(ctx, ntList)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(ntList.Items).To(BeEmpty(), "NodeTemplate should be deleted")
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())
			err = k8sClient.DeleteAllOf(ctx, &corev1.Node{})
			Expect(err).NotTo(HaveOccurred())
			stopFunc()
			time.Sleep(100 * time.Millisecond)
		})

		It("should successfully allocate the nodes", func() {
			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}
			By("creating NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 1,
					Nodes:    2,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"test-label": "foo",
							},
							Annotations: map[string]string{
								"test-annotation": "bar",
							},
						},
						Spec: nyallocatorv1.NodeConfigurationSpec{
							Taints: []corev1.Taint{
								{
									Key:    "test-taint",
									Value:  "baz",
									Effect: corev1.TaintEffectNoSchedule,
								},
							},
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test", true)

			By("checking node is properly configured")
			n := &corev1.NodeList{}
			err = k8sClient.List(ctx, n, client.MatchingLabels{"nyallocator.cybozu.io/node-template": "test"})
			Expect(err).NotTo(HaveOccurred())
			Expect(n.Items).To(HaveLen(2), "should have allocated 2 nodes")
			for _, node := range n.Items {
				Expect(node.Labels).To(HaveKeyWithValue("test-label", "foo"), "node should have the correct label")
				Expect(node.Annotations).To(HaveKeyWithValue("test-annotation", "bar"), "node should have the correct annotation")
				Expect(node.Spec.Taints).To(ContainElement(corev1.Taint{
					Key:    "test-taint",
					Value:  "baz",
					Effect: corev1.TaintEffectNoSchedule,
				}), "node should have the correct taint")
			}

			By("checking metrics are exposed correctly")
			resp, err := http.Get("http://localhost:8080/metrics")
			Expect(err).NotTo(HaveOccurred())
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(body)).To(ContainSubstring("nyallocator_desired_nodes{nodetemplate=\"test\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_current_nodes{nodetemplate=\"test\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_sufficient_nodes{nodetemplate=\"test\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_spare_nodes{nodetemplate=\"test\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_reconcile_success{nodetemplate=\"test\"} 1"))
		})

		It("should not allocate nodes when dry run is enabled", func() {
			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}
			By("creating NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   true,
					Priority: 1,
					Nodes:    2,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"foo": "bar",
							},
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test", false)

			By("checking Node status")
			Eventually(func(g Gomega) {
				nodes := &corev1.NodeList{}
				err := k8sClient.List(ctx, nodes)
				g.Expect(err).NotTo(HaveOccurred())
				allUnchanged := true
			L:
				for _, node := range nodes.Items {
					for _, taint := range node.Spec.Taints {
						if taint.Key == "node.cybozu.io/spare" {
							continue L
						}
					}
					allUnchanged = false
				}
				g.Expect(allUnchanged).To(BeTrue())
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())
		})

		It("should allocate nodes by following the order of priority", func() {
			By("creating NodeTemplate")
			// Create NodeTemplates before creating Nodes to allocate the controller can handle multiple templates correctly.
			nodeTemplate1 := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test1",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 10,
					Nodes:    2,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"foo": "bar",
							},
						},
					},
				},
			}
			nodeTemplate2 := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test2",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 100,
					Nodes:    2,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"foo": "bar",
							},
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate1)
			Expect(err).NotTo(HaveOccurred())
			err = k8sClient.Create(ctx, nodeTemplate2)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test1", false)
			checkNodeTemplateStatus("test2", false)

			By("checking the insufficient reason")
			// There are no spare nodes to compete for, so the priority does not matter yet.
			nt := &nyallocatorv1.NodeTemplate{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test1"}, nt)
			Expect(err).NotTo(HaveOccurred())
			for _, condition := range nt.Status.Conditions {
				if condition.Type == "Sufficient" {
					Expect(condition.Status).To(Equal(metav1.ConditionFalse))
					Expect(condition.Reason).To(Equal("NoSpareNodesFound"))
					break
				}
			}

			By("checking the insufficient reason")
			nt = &nyallocatorv1.NodeTemplate{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test2"}, nt)
			Expect(err).NotTo(HaveOccurred())
			for _, condition := range nt.Status.Conditions {
				if condition.Type == "Sufficient" {
					Expect(condition.Status).To(Equal(metav1.ConditionFalse))
					Expect(condition.Reason).To(Equal("NoSpareNodesFound"))
					break
				}
			}

			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test1", false)
			checkNodeTemplateStatus("test2", true)

			By("checking the insufficient reason is changed")
			Eventually(func(g Gomega) {
				nt = &nyallocatorv1.NodeTemplate{}
				err = k8sClient.Get(ctx, client.ObjectKey{Name: "test1"}, nt)
				g.Expect(err).NotTo(HaveOccurred())
				for _, condition := range nt.Status.Conditions {
					if condition.Type == "Sufficient" {
						g.Expect(condition.Status).To(Equal(metav1.ConditionFalse))
						g.Expect(condition.Reason).To(Equal("NoSpareNodesFound"))
						break
					}
				}
			}).WithTimeout(30 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())

			By("checking nodes are created according to priority")
			Eventually(func(g Gomega) {
				var n1, n2 corev1.NodeList
				err := k8sClient.List(ctx, &n1, client.MatchingLabels{"nyallocator.cybozu.io/node-template": "test1"})
				g.Expect(err).NotTo(HaveOccurred())
				err = k8sClient.List(ctx, &n2, client.MatchingLabels{"nyallocator.cybozu.io/node-template": "test2"})
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(n1.Items).To(HaveLen(1))
				g.Expect(n2.Items).To(HaveLen(2))
			}).WithTimeout(20 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())

			By("checking metrics are exposed correctly")
			resp, err := http.Get("http://localhost:8080/metrics")
			Expect(err).NotTo(HaveOccurred())
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(body)).To(ContainSubstring("nyallocator_desired_nodes{nodetemplate=\"test1\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_desired_nodes{nodetemplate=\"test2\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_current_nodes{nodetemplate=\"test1\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_current_nodes{nodetemplate=\"test2\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_sufficient_nodes{nodetemplate=\"test1\"} 0"))
			Expect(string(body)).To(ContainSubstring("nyallocator_sufficient_nodes{nodetemplate=\"test2\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_spare_nodes{nodetemplate=\"test1\"} 0"))
			Expect(string(body)).To(ContainSubstring("nyallocator_spare_nodes{nodetemplate=\"test2\"} 0"))
			Expect(string(body)).To(ContainSubstring("nyallocator_reconcile_success{nodetemplate=\"test1\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_reconcile_success{nodetemplate=\"test2\"} 1"))

			By("adding a new spare node")
			newNode := newNode("node4").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build()
			err = k8sClient.Create(ctx, &newNode)
			Expect(err).NotTo(HaveOccurred())

			By("checking node4 is used")
			Eventually(func(g Gomega) {
				node := &corev1.Node{}
				err := k8sClient.Get(ctx, client.ObjectKey{Name: "node4"}, node)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(node.Labels).To(HaveKeyWithValue("nyallocator.cybozu.io/node-template", "test1"))
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test1", true)
			checkNodeTemplateStatus("test2", true)

			By("checking metrics are exposed correctly")
			resp, err = http.Get("http://localhost:8080/metrics")
			Expect(err).NotTo(HaveOccurred())
			body, err = io.ReadAll(resp.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(body)).To(ContainSubstring("nyallocator_desired_nodes{nodetemplate=\"test1\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_desired_nodes{nodetemplate=\"test2\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_current_nodes{nodetemplate=\"test1\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_current_nodes{nodetemplate=\"test2\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_sufficient_nodes{nodetemplate=\"test1\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_sufficient_nodes{nodetemplate=\"test2\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_spare_nodes{nodetemplate=\"test1\"} 0"))
			Expect(string(body)).To(ContainSubstring("nyallocator_spare_nodes{nodetemplate=\"test2\"} 0"))
			Expect(string(body)).To(ContainSubstring("nyallocator_reconcile_success{nodetemplate=\"test1\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_reconcile_success{nodetemplate=\"test2\"} 1"))
		})

		It("should replace nodes when node is deleted", func() {
			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}
			By("creating NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 1,
					Nodes:    3,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"foo": "bar",
							},
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test", true)

			By("deleting an existing node")
			err = k8sClient.Delete(ctx, &nodes[0])
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status after deletion")
			checkNodeTemplateStatus("test", false)

			By("checking the insufficient reason")
			// The first reconciliation after the deletion returns before searching spare nodes,
			// so the reason is ReconcileError. Wait until the next reconciliation updates the reason.
			nt := &nyallocatorv1.NodeTemplate{}
			Eventually(func(g Gomega) {
				err := k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nt)
				g.Expect(err).NotTo(HaveOccurred())
				for _, condition := range nt.Status.Conditions {
					if condition.Type == "Sufficient" {
						g.Expect(condition.Status).To(Equal(metav1.ConditionFalse))
						g.Expect(condition.Reason).To(Equal("NoSpareNodesFound"))
						break
					}
				}
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())

			By("checking metrics are exposed correctly")
			resp, err := http.Get("http://localhost:8080/metrics")
			Expect(err).NotTo(HaveOccurred())
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(body)).To(ContainSubstring("nyallocator_desired_nodes{nodetemplate=\"test\"} 3"))
			Expect(string(body)).To(ContainSubstring("nyallocator_current_nodes{nodetemplate=\"test\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_sufficient_nodes{nodetemplate=\"test\"} 0"))
			Expect(string(body)).To(ContainSubstring("nyallocator_spare_nodes{nodetemplate=\"test\"} 0"))
			Expect(string(body)).To(ContainSubstring("nyallocator_reconcile_success{nodetemplate=\"test\"} 1"))

			By("adding a new spare node")
			newNode := newNode("node4").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build()
			err = k8sClient.Create(ctx, &newNode)
			Expect(err).NotTo(HaveOccurred())

			By("checking node4 is used")
			Eventually(func(g Gomega) {
				node := &corev1.Node{}
				err := k8sClient.Get(ctx, client.ObjectKey{Name: "node4"}, node)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(node.Labels).To(HaveKeyWithValue("nyallocator.cybozu.io/node-template", "test"))
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())

			By("checking NodeTemplate status after adding new node")
			checkNodeTemplateStatus("test", true)

			By("checking metrics are exposed correctly")
			resp, err = http.Get("http://localhost:8080/metrics")
			Expect(err).NotTo(HaveOccurred())
			defer resp.Body.Close()
			body, err = io.ReadAll(resp.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(body)).To(ContainSubstring("nyallocator_desired_nodes{nodetemplate=\"test\"} 3"))
			Expect(string(body)).To(ContainSubstring("nyallocator_current_nodes{nodetemplate=\"test\"} 3"))
			Expect(string(body)).To(ContainSubstring("nyallocator_sufficient_nodes{nodetemplate=\"test\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_spare_nodes{nodetemplate=\"test\"} 0"))
			Expect(string(body)).To(ContainSubstring("nyallocator_reconcile_success{nodetemplate=\"test\"} 1"))
		})

		It("should update nodes when the NodeTemplate is updated", func() {
			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}
			By("creating NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 1,
					Nodes:    3,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"test-label": "foo",
							},
							Annotations: map[string]string{
								"test-annotation": "foo",
							},
						},
						Spec: nyallocatorv1.NodeConfigurationSpec{
							Taints: []corev1.Taint{
								{
									Key:    "test-taint",
									Value:  "foo",
									Effect: corev1.TaintEffectNoSchedule,
								},
							},
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test", true)

			By("checking Node status")
			allNodes := &corev1.NodeList{}
			err = k8sClient.List(ctx, allNodes)
			Expect(err).NotTo(HaveOccurred())

			for _, node := range allNodes.Items {
				Expect(node.Labels).To(HaveKeyWithValue("test-label", "foo"), "node should have the correct label")
			}

			By("updating NodeTemplate")
			nodeTemplate = &nyallocatorv1.NodeTemplate{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())
			nodeTemplate.Spec.Template.Metadata.Labels["test-label"] = "bar"
			nodeTemplate.Spec.Template.Metadata.Labels["new-label"] = "baz"
			nodeTemplate.Spec.Template.Metadata.Annotations["test-annotation"] = "bar"
			nodeTemplate.Spec.Template.Metadata.Annotations["new-annotation"] = "baz"
			nodeTemplate.Spec.Template.Spec.Taints[0] = corev1.Taint{
				Key:    "test-taint",
				Value:  "bar",
				Effect: corev1.TaintEffectNoExecute,
			}
			nodeTemplate.Spec.Template.Spec.Taints = append(nodeTemplate.Spec.Template.Spec.Taints, corev1.Taint{
				Key:    "new-taint",
				Value:  "baz",
				Effect: corev1.TaintEffectNoSchedule,
			})

			err = k8sClient.Update(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status after update")
			checkNodeTemplateStatus("test", true)

			By("checking Node status after update")
			allNodes = &corev1.NodeList{}
			err = k8sClient.List(ctx, allNodes)
			Expect(err).NotTo(HaveOccurred())
			for _, node := range allNodes.Items {
				Expect(node.Labels).To(HaveKeyWithValue("test-label", "bar"))
				Expect(node.Labels).To(HaveKeyWithValue("new-label", "baz"))
				Expect(node.Annotations).To(HaveKeyWithValue("test-annotation", "bar"))
				Expect(node.Annotations).To(HaveKeyWithValue("new-annotation", "baz"))
				Expect(node.Spec.Taints).To(ContainElement(corev1.Taint{
					Key:    "test-taint",
					Value:  "bar",
					Effect: corev1.TaintEffectNoExecute,
				}))
				Expect(node.Spec.Taints).To(ContainElement(corev1.Taint{
					Key:    "new-taint",
					Value:  "baz",
					Effect: corev1.TaintEffectNoSchedule,
				}), "node should have the new taint node:"+node.Name)
			}

			By("removing label, annotation, taint from NodeTemplate")
			nodeTemplate = &nyallocatorv1.NodeTemplate{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())
			delete(nodeTemplate.Spec.Template.Metadata.Labels, "new-label")
			delete(nodeTemplate.Spec.Template.Metadata.Annotations, "new-annotation")
			nodeTemplate.Spec.Template.Spec.Taints = []corev1.Taint{
				{
					Key:    "test-taint",
					Value:  "bar",
					Effect: corev1.TaintEffectNoExecute,
				},
			}
			err = k8sClient.Update(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status after update")
			checkNodeTemplateStatus("test", true)

			By("checking label, annotation, taint are not removed from Node")
			allNodes = &corev1.NodeList{}
			err = k8sClient.List(ctx, allNodes)
			Expect(err).NotTo(HaveOccurred())
			for _, node := range allNodes.Items {
				Expect(node.Labels).To(HaveKeyWithValue("test-label", "bar"))
				Expect(node.Labels).To(HaveKeyWithValue("new-label", "baz"))
				Expect(node.Annotations).To(HaveKeyWithValue("test-annotation", "bar"))
				Expect(node.Annotations).To(HaveKeyWithValue("new-annotation", "baz"))
				Expect(node.Spec.Taints).To(ContainElement(corev1.Taint{
					Key:    "test-taint",
					Value:  "bar",
					Effect: corev1.TaintEffectNoExecute,
				}))
				Expect(node.Spec.Taints).To(ContainElement(corev1.Taint{
					Key:    "new-taint",
					Value:  "baz",
					Effect: corev1.TaintEffectNoSchedule,
				}), "node should have the new taint node:"+node.Name)
			}

			By("checking metrics are exposed correctly")
			resp, err := http.Get("http://localhost:8080/metrics")
			Expect(err).NotTo(HaveOccurred())
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(body)).To(ContainSubstring("nyallocator_reconcile_success{nodetemplate=\"test\"} 1"))

			By("changing the NodeTemplate to invalid configuration")
			nodeTemplate = &nyallocatorv1.NodeTemplate{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())
			nodeTemplate.Spec.Template.Metadata.Labels["test-label?"] = "invalid"
			err = k8sClient.Update(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status after invalid update")
			Expect(err).NotTo(HaveOccurred())
			Eventually(func(g Gomega) {
				nt := &nyallocatorv1.NodeTemplate{}
				err = k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nt)
				g.Expect(err).NotTo(HaveOccurred())
				for _, condition := range nt.Status.Conditions {
					if condition.Type == "ReconcileSuccess" {
						g.Expect(condition.Status).To(Equal(metav1.ConditionFalse))
						g.Expect(condition.Reason).To(Equal("ReconcileError"))
						break
					}
				}
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())

			By("checking metrics are exposed correctly")
			resp, err = http.Get("http://localhost:8080/metrics")
			Expect(err).NotTo(HaveOccurred())
			defer resp.Body.Close()
			body, err = io.ReadAll(resp.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(body)).To(ContainSubstring("nyallocator_reconcile_success{nodetemplate=\"test\"} 0"))

		})

		It("should update nodes even when the allocation is failed", func() {
			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}

			By("creating NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 1,
					Nodes:    4,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"test-label": "foo",
							},
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test", false)
			// The NodeTemplate may be reconciled before the cache observes the created nodes.
			// In that case, the status is insufficient with no nodes, so wait until all nodes are allocated.
			nt := &nyallocatorv1.NodeTemplate{}
			Eventually(func(g Gomega) {
				err := k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nt)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(nt.Status.CurrentNodes).To(Equal(3))
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())

			By("updating NodeTemplate")
			nt.Spec.Template.Metadata.Labels["new-label"] = "bar"
			err = k8sClient.Update(ctx, nt)
			Expect(err).NotTo(HaveOccurred())

			By("waiting for the NodeTemplate to be updated")
			checkNodeTemplateStatus("test", false)

			By("checking Node status after update")
			allNodes := &corev1.NodeList{}
			err = k8sClient.List(ctx, allNodes)
			Expect(err).NotTo(HaveOccurred())
			for _, node := range allNodes.Items {
				Expect(node.Labels).To(HaveKeyWithValue("test-label", "foo"))
				Expect(node.Labels).To(HaveKeyWithValue("new-label", "bar"))
			}

			By("creating high priority NodeTemplate")
			highPriorityNodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-high-priority",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					// Dry run keeps this NodeTemplate insufficient, so it keeps competing for the spare node.
					DryRun:   true,
					Priority: 10,
					Nodes:    1,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"test-label": "foo",
							},
						},
					},
				},
			}
			err = k8sClient.Create(ctx, highPriorityNodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test-high-priority", false)

			By("creating a spare Node that both NodeTemplates can allocate")
			spareNode := newNode("node4").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build()
			err = k8sClient.Create(ctx, &spareNode)
			Expect(err).NotTo(HaveOccurred())

			By("checking the insufficient reason of the original NodeTemplate is changed")
			Eventually(func(g Gomega) {
				nt = &nyallocatorv1.NodeTemplate{}
				err = k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nt)
				g.Expect(err).NotTo(HaveOccurred())
				for _, condition := range nt.Status.Conditions {
					if condition.Type == "Sufficient" {
						g.Expect(condition.Status).To(Equal(metav1.ConditionFalse))
						g.Expect(condition.Reason).To(Equal("HighPriorityNodeTemplateExists"))
						break
					}
				}
			}).WithTimeout(30 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())

			By("updating the original NodeTemplate")
			nt = &nyallocatorv1.NodeTemplate{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nt)
			Expect(err).NotTo(HaveOccurred())
			nt.Spec.Template.Metadata.Labels["new-label2"] = "baz"
			err = k8sClient.Update(ctx, nt)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status after update")
			checkNodeTemplateStatus("test", false)

			By("checking Node status after update")
			allNodes = &corev1.NodeList{}
			err = k8sClient.List(ctx, allNodes, client.MatchingLabels{"nyallocator.cybozu.io/node-template": "test"})
			Expect(err).NotTo(HaveOccurred())
			Expect(allNodes.Items).To(HaveLen(3))
			for _, node := range allNodes.Items {
				Expect(node.Labels).To(HaveKeyWithValue("test-label", "foo"))
				Expect(node.Labels).To(HaveKeyWithValue("new-label", "bar"))
				Expect(node.Labels).To(HaveKeyWithValue("new-label2", "baz"))
			}

			By("checking the spare Node is not allocated")
			node4 := &corev1.Node{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "node4"}, node4)
			Expect(err).NotTo(HaveOccurred())
			Expect(node4.Labels).NotTo(HaveKey("nyallocator.cybozu.io/node-template"))
		})

		It("should not be blocked by a higher priority NodeTemplate that does not compete for the same spare nodes", func() {
			By("creating high priority NodeTemplate that no nodes match")
			highPriorityNodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-high-priority",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					Priority: 100,
					Nodes:    1,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
							"machine-type":                   "b",
						},
					},
				},
			}
			err := k8sClient.Create(ctx, highPriorityNodeTemplate)
			Expect(err).NotTo(HaveOccurred())
			checkNodeTemplateStatus("test-high-priority", false)

			By("creating low priority NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					Priority: 1,
					Nodes:    2,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
							"machine-type":                   "a",
						},
					},
				},
			}
			err = k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())
			checkNodeTemplateStatus("test", false)

			By("creating Nodes that only the low priority NodeTemplate can allocate")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true", "machine-type": "a"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true", "machine-type": "a"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}

			By("checking the low priority NodeTemplate becomes sufficient")
			checkNodeTemplateStatus("test", true)
			var allocated corev1.NodeList
			err = k8sClient.List(ctx, &allocated, client.MatchingLabels{"nyallocator.cybozu.io/node-template": "test"})
			Expect(err).NotTo(HaveOccurred())
			Expect(allocated.Items).To(HaveLen(2))

			By("checking the high priority NodeTemplate is still insufficient")
			nt := &nyallocatorv1.NodeTemplate{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test-high-priority"}, nt)
			Expect(err).NotTo(HaveOccurred())
			Expect(isSufficient(nt)).To(BeFalse())
			Expect(nt.Status.CurrentNodes).To(Equal(0))
		})

		It("should sync configurations of nodes when node is updated", func() {
			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}
			By("creating NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 1,
					Nodes:    3,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"test-label": "foo",
							},
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test", true)

			By("changing a node's configuration")
			nodeToUpdate := &corev1.Node{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "node1"}, nodeToUpdate)
			Expect(err).NotTo(HaveOccurred())
			nodeToUpdate.Spec.Taints = append(nodeToUpdate.Spec.Taints, corev1.Taint{
				Key:    "extra-taint",
				Value:  "true",
				Effect: corev1.TaintEffectNoSchedule,
			})
			err = k8sClient.Update(ctx, nodeToUpdate)
			Expect(err).NotTo(HaveOccurred())

			By("checking node's configuration is synced")
			Eventually(func(g Gomega) {
				updatedNode := &corev1.Node{}
				err := k8sClient.Get(ctx, client.ObjectKey{Name: "node1"}, updatedNode)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(updatedNode.Spec.Taints).To(ContainElement(corev1.Taint{
					Key:    "extra-taint",
					Value:  "true",
					Effect: corev1.TaintEffectNoSchedule,
				}))
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())
		})

		It("should select node based on score", func() {
			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true", "topology.kubernetes.io/zone": "rack0"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true", "topology.kubernetes.io/zone": "rack1"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true", "topology.kubernetes.io/zone": "rack2"}).withSpareTaint().build(),
				newNode("node4").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true", "topology.kubernetes.io/zone": "rack0"}).withSpareTaint().build(),
				newNode("node5").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true", "topology.kubernetes.io/zone": "rack1"}).withSpareTaint().build(),
				newNode("node6").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true", "topology.kubernetes.io/zone": "rack2"}).withSpareTaint().build(),
				newNode("node7").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true", "topology.kubernetes.io/zone": "rack0"}).withSpareTaint().build(),
				newNode("node8").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true", "topology.kubernetes.io/zone": "rack1"}).withSpareTaint().build(),
				newNode("node9").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true", "topology.kubernetes.io/zone": "rack2"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}
			By("creating NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 1,
					Nodes:    6,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"test-label": "foo",
							},
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test", true)

			By("counting nodes in each zone")
			allocatedNode := &corev1.NodeList{}
			err = k8sClient.List(ctx, allocatedNode, client.MatchingLabels{"nyallocator.cybozu.io/node-template": "test"})
			Expect(err).NotTo(HaveOccurred())
			zoneCount := make(map[string]int)
			for _, node := range allocatedNode.Items {
				if val, ok := node.Labels["topology.kubernetes.io/zone"]; ok {
					zoneCount[val]++
				}
			}
			for key, count := range zoneCount {
				Expect(count).To(BeNumerically("==", 2), "each zone should have 2 nodes, but got %d in zone %s", count, key)
			}
		})

		It("should select nodes based on matching labels", func() {
			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/type1": "true", "topology.kubernetes.io/zone": "rack0", "custom-label": "foo"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/type1": "true", "topology.kubernetes.io/zone": "rack1", "custom-label": "foo"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/type1": "true", "topology.kubernetes.io/zone": "rack2", "custom-label": "foo"}).withSpareTaint().build(),
				newNode("node4").withLabel(map[string]string{"node-role.kubernetes.io/type2": "true", "topology.kubernetes.io/zone": "rack0", "custom-label": "bar"}).withSpareTaint().build(),
				newNode("node5").withLabel(map[string]string{"node-role.kubernetes.io/type2": "true", "topology.kubernetes.io/zone": "rack1", "custom-label": "bar"}).withSpareTaint().build(),
				newNode("node6").withLabel(map[string]string{"node-role.kubernetes.io/type2": "true", "topology.kubernetes.io/zone": "rack2", "custom-label": "bar"}).withSpareTaint().build(),
				newNode("node7").withLabel(map[string]string{"node-role.kubernetes.io/type2": "true", "topology.kubernetes.io/zone": "rack0", "custom-label": "foo"}).withSpareTaint().build(),
				newNode("node8").withLabel(map[string]string{"node-role.kubernetes.io/type2": "true", "topology.kubernetes.io/zone": "rack1", "custom-label": "foo"}).withSpareTaint().build(),
				newNode("node9").withLabel(map[string]string{"node-role.kubernetes.io/type2": "true", "topology.kubernetes.io/zone": "rack2", "custom-label": "foo"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}

			By("creating NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 1,
					Nodes:    1,
					Selector: &metav1.LabelSelector{
						MatchExpressions: []metav1.LabelSelectorRequirement{
							{
								Key:      "custom-label",
								Operator: metav1.LabelSelectorOpIn,
								Values:   []string{"foo"},
							},
							{
								Key:      "node-role.kubernetes.io/type2",
								Operator: metav1.LabelSelectorOpIn,
								Values:   []string{"true"},
							},
							{
								Key:      "topology.kubernetes.io/zone",
								Operator: metav1.LabelSelectorOpNotIn,
								Values:   []string{"rack0", "rack1"},
							},
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"test-label": "foo",
							},
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test", true)

			By("checking Node status")
			allocatedNode := &corev1.NodeList{}
			err = k8sClient.List(ctx, allocatedNode, client.MatchingLabels{"nyallocator.cybozu.io/node-template": "test"})
			Expect(err).NotTo(HaveOccurred())
			Expect(allocatedNode.Items).To(HaveLen(1), "should have created 1 node")
			Expect(allocatedNode.Items[0].Name).To(Equal("node9"), "should have selected node9 based on the label selector")
		})

		It("should remove reference label from nodes when selector of node template is unmatch", func() {
			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node4").withLabel(map[string]string{"node-role.kubernetes.io/worker2": "true"}).withSpareTaint().build(),
				newNode("node5").withLabel(map[string]string{"node-role.kubernetes.io/worker2": "true"}).withSpareTaint().build(),
				newNode("node6").withLabel(map[string]string{"node-role.kubernetes.io/worker2": "true"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}

			By("creating NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 1,
					Nodes:    3,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"test-label": "foo",
							},
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test", true)

			By("changing NodeTemplate selector")
			nodeTemplate = &nyallocatorv1.NodeTemplate{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())
			nodeTemplate.Spec.Selector = &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"node-role.kubernetes.io/worker2": "true",
				},
			}
			err = k8sClient.Update(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status after update")
			checkNodeTemplateStatus("test", true)

			By("checking nodes has no reference labels and out-of-management labels")
			workerNodes := &corev1.NodeList{}
			err = k8sClient.List(ctx, workerNodes, client.MatchingLabels{"node-role.kubernetes.io/worker": "true"})
			Expect(err).NotTo(HaveOccurred())
			for _, node := range workerNodes.Items {
				Expect(node.Labels).NotTo(HaveKeyWithValue("nyallocator.cybozu.io/node-template", "test"))
				Expect(node.Labels).To(HaveKeyWithValue("nyallocator.cybozu.io/out-of-management", "test"))
				Expect(node.Labels).To(HaveKeyWithValue("node-role.kubernetes.io/out-of-management", "true"))
			}

			By("checking new selected nodes are configured correctly")
			worker2Nodes := &corev1.NodeList{}
			err = k8sClient.List(ctx, worker2Nodes, client.MatchingLabels{"node-role.kubernetes.io/worker2": "true"})
			Expect(err).NotTo(HaveOccurred())
			for _, node := range worker2Nodes.Items {
				Expect(node.Labels).To(HaveKeyWithValue("nyallocator.cybozu.io/node-template", "test"))
				Expect(node.Labels).To(HaveKeyWithValue("test-label", "foo"))
			}

			By("changing selector to unexisting nodes")
			nodeTemplate = &nyallocatorv1.NodeTemplate{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())
			nodeTemplate.Spec.Selector = &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"node-role.kubernetes.io/worker3": "true",
				},
			}
			err = k8sClient.Update(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status after update")
			checkNodeTemplateStatus("test", false)
			// The first reconciliation after the update only removes the reference labels from the nodes,
			// so the reason is ReconcileError. Wait until the next reconciliation updates the reason.
			Eventually(func(g Gomega) {
				nodeTemplate = &nyallocatorv1.NodeTemplate{}
				err := k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nodeTemplate)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(nodeTemplate.Status.CurrentNodes).To(Equal(0))
				for _, condition := range nodeTemplate.Status.Conditions {
					if condition.Type == "Sufficient" {
						g.Expect(condition.Status).To(Equal(metav1.ConditionFalse))
						g.Expect(condition.Reason).To(Equal("NoSpareNodesFound"))
					}
				}
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())
		})

		It("should remove reference label from nodes when NodeTemplate is deleted", func() {
			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}

			By("creating NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 1,
					Nodes:    3,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
					Template: nyallocatorv1.NodeConfiguration{
						Metadata: nyallocatorv1.NodeConfigurationMetadata{
							Labels: map[string]string{
								"test-label": "foo",
							},
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test", true)

			By("checking NodeTemplate has a finalizer")
			nt := &nyallocatorv1.NodeTemplate{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nt)
			Expect(err).NotTo(HaveOccurred())
			Expect(nt.ObjectMeta.Finalizers).To(ContainElement("nyallocator.cybozu.io/finalizer"))

			By("deleting NodeTemplate")
			err = k8sClient.Delete(ctx, nt)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate is deleted")
			Eventually(func(g Gomega) {
				nt := &nyallocatorv1.NodeTemplate{}
				err := k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nt)
				g.Expect(err).To(HaveOccurred())
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())

			By("checking nodes has no reference label")
			allNodes := &corev1.NodeList{}
			err = k8sClient.List(ctx, allNodes)
			Expect(err).NotTo(HaveOccurred())
			for _, node := range allNodes.Items {
				Expect(node.Labels).NotTo(HaveKey("nyallocator.cybozu.io/node-template"))
			}

			By("checking metrics are exposed correctly")
			Eventually(func(g Gomega) {
				resp, err := http.Get("http://localhost:8080/metrics")
				g.Expect(err).NotTo(HaveOccurred())
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(string(body)).NotTo(ContainSubstring("nyallocator_desired_nodes{nodetemplate=\"test\"}"))
				g.Expect(string(body)).NotTo(ContainSubstring("nyallocator_current_nodes{nodetemplate=\"test\"}"))
				g.Expect(string(body)).NotTo(ContainSubstring("nyallocator_sufficient_nodes{nodetemplate=\"test\"}"))
				g.Expect(string(body)).NotTo(ContainSubstring("nyallocator_spare_nodes{nodetemplate=\"test\"}"))
				g.Expect(string(body)).NotTo(ContainSubstring("nyallocator_reconcile_success{nodetemplate=\"test\"}"))
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())
		})

		It("should check annotations metrics", func() {
			By("creating Node")
			nodes := []corev1.Node{
				newNode("node1").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node2").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
				newNode("node3").withLabel(map[string]string{"node-role.kubernetes.io/worker": "true"}).withSpareTaint().build(),
			}
			for _, node := range nodes {
				err := k8sClient.Create(ctx, &node)
				Expect(err).NotTo(HaveOccurred())
			}
			By("creating NodeTemplate")
			nodeTemplate := &nyallocatorv1.NodeTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
					Annotations: map[string]string{
						"test-annotation1": "foo",
						"test-annotation2": "bar",
					},
				},
				Spec: nyallocatorv1.NodeTemplateSpec{
					DryRun:   false,
					Priority: 1,
					Nodes:    2,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"node-role.kubernetes.io/worker": "true",
						},
					},
				},
			}
			err := k8sClient.Create(ctx, nodeTemplate)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate status")
			checkNodeTemplateStatus("test", true)

			By("checking metrics are exposed correctly")
			resp, err := http.Get("http://localhost:8080/metrics")
			Expect(err).NotTo(HaveOccurred())
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(body)).To(ContainSubstring("nyallocator_desired_nodes{nodetemplate=\"test\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_current_nodes{nodetemplate=\"test\"} 2"))
			Expect(string(body)).To(ContainSubstring("nyallocator_sufficient_nodes{nodetemplate=\"test\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_spare_nodes{nodetemplate=\"test\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_reconcile_success{nodetemplate=\"test\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_annotations{key=\"test-annotation1\",nodetemplate=\"test\",value=\"foo\"} 1"))
			Expect(string(body)).To(ContainSubstring("nyallocator_annotations{key=\"test-annotation2\",nodetemplate=\"test\",value=\"bar\"} 1"))

			By("Deleting Annotation and checking metrics are updated")
			nt := &nyallocatorv1.NodeTemplate{}
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nt)
			Expect(err).NotTo(HaveOccurred())
			delete(nt.Annotations, "test-annotation1")
			err = k8sClient.Update(ctx, nt)
			Expect(err).NotTo(HaveOccurred())
			Eventually(func(g Gomega) {
				resp, err := http.Get("http://localhost:8080/metrics")
				g.Expect(err).NotTo(HaveOccurred())
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(string(body)).NotTo(ContainSubstring("nyallocator_annotations{key=\"test-annotation1\",nodetemplate=\"test\",value=\"foo\"} 1"))
				g.Expect(string(body)).To(ContainSubstring("nyallocator_annotations{key=\"test-annotation2\",nodetemplate=\"test\",value=\"bar\"} 1"))
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())

			By("Deleting NodeTemplate and checking metrics are removed")
			err = k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nt)
			Expect(err).NotTo(HaveOccurred())
			err = k8sClient.Delete(ctx, nt)
			Expect(err).NotTo(HaveOccurred())

			By("checking NodeTemplate is deleted")
			Eventually(func(g Gomega) {
				nt := &nyallocatorv1.NodeTemplate{}
				err := k8sClient.Get(ctx, client.ObjectKey{Name: "test"}, nt)
				g.Expect(err).To(HaveOccurred())
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())

			Eventually(func(g Gomega) {
				resp, err := http.Get("http://localhost:8080/metrics")
				g.Expect(err).NotTo(HaveOccurred())
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(string(body)).NotTo(ContainSubstring("nyallocator_annotations"))
			}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())
		})
	})
})

type NodeBuilder struct {
	corev1.Node
}

func newNode(name string) NodeBuilder {
	return NodeBuilder{
		Node: corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name: name,
			},
		},
	}
}

func (n NodeBuilder) withSpareTaint() NodeBuilder {
	n.Spec.Taints = append(n.Spec.Taints, corev1.Taint{
		Key:    "node.cybozu.io/spare",
		Value:  "true",
		Effect: corev1.TaintEffectNoSchedule,
	})
	return n
}

func (n NodeBuilder) withLabel(labels map[string]string) NodeBuilder {
	if n.ObjectMeta.Labels == nil {
		n.ObjectMeta.Labels = make(map[string]string)
	}
	for k, v := range labels {
		n.ObjectMeta.Labels[k] = v
	}
	return n
}
func (n NodeBuilder) build() corev1.Node {
	return n.Node
}

func checkNodeTemplateStatus(name string, expectSufficient bool) {
	Eventually(func(g Gomega) {
		nt := &nyallocatorv1.NodeTemplate{}
		err := k8sClient.Get(ctx, client.ObjectKey{Name: name}, nt)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(nt.Status.ReconcileInfo.ObservedGeneration).To(Equal(nt.ObjectMeta.Generation))
		if expectSufficient {
			g.Expect(isSufficient(nt)).To(BeTrue())
		} else {
			g.Expect(isSufficient(nt)).To(BeFalse())
		}
	}).WithTimeout(10 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())
}
